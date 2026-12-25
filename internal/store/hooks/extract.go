// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// ExtractCommand pulls the shell command out of a PreToolUse hook payload.
//
// The on-wire shape comes from adapter.HookPayloadFormat — never from a
// The argv-with-shell-wrapper case MUST take element [2]: space-joining would hide the real script behind the -lc flag
// and silently defeat every pattern.
func ExtractCommand(format adapter.HookPayloadFormat, payload []byte) (string, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return "", false, fmt.Errorf("invalid hook payload: %w", err)
	}

	switch format {
	case adapter.HookPayloadAntigravity:
		toolCall, _ := doc["toolCall"].(map[string]any)
		args, _ := toolCall["args"].(map[string]any)
		if cmd, ok := args["CommandLine"].(string); ok {
			return cmd, true, nil
		}
		return "", false, nil // not a run_command call
	case adapter.HookPayloadPreToolUse:
		toolInput, _ := doc["tool_input"].(map[string]any)
		// Codex hands apply_patch the patch text as tool_input.command.
		if toolInput == nil || doc["tool_name"] == "apply_patch" {
			return "", false, nil
		}
		switch cmd := toolInput["command"].(type) {
		case string:
			return cmd, true, nil
		case []any:
			return extractArgv(cmd)
		}
		return "", false, nil
	}
	return "", false, nil
}

func extractArgv(argv []any) (string, bool, error) {
	parts := make([]string, 0, len(argv))
	for _, v := range argv {
		s, ok := v.(string)
		if !ok {
			return "", false, fmt.Errorf("non-string argv element %v", v)
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return "", false, nil
	}
	// ["bash","-lc","<script>"], ["sh","-c","<script>"], ["bash","-l","-c","<script>"],
	// ["bash","-o","pipefail","-c","<script>"] → the argument after a short-flag
	// cluster containing 'c'. Long flags (--norc, --rcfile) are not -c.
	if isShell(parts[0]) {
		for i := 1; i < len(parts); i++ {
			f := parts[i]
			if !strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "+") {
				break // shell invoked on a script file, not -c — fall through to join
			}
			if strings.HasPrefix(f, "--") {
				continue
			}
			if f[0] == '-' && strings.Contains(f, "c") {
				if i+1 < len(parts) && parts[i+1] == "--" {
					i++ // `bash -c -- SCRIPT`
				}
				if i+1 < len(parts) {
					return parts[i+1], true, nil
				}
				break
			}
			if strings.ContainsAny(f[1:], "oO") && i+1 < len(parts) {
				i++ // -o pipefail: the option name is not the script
			}
		}
	}
	// Bare argv: join for whole-string glob matching, quoting what the shell would split.
	for i, a := range parts {
		if a == "" || strings.ContainsFunc(a, func(r rune) bool { return !safeShellRune(r) }) {
			parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " "), true, nil
}

func safeShellRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_@%+=:,./-", r)
}

func isShell(s string) bool {
	base := s
	if i := strings.LastIndex(s, "/"); i >= 0 {
		base = s[i+1:]
	}
	return slices.Contains(shellNames, base)
}

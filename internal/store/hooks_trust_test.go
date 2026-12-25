// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// Hashes from a second implementation, itself checked against records codex
// 0.174 wrote. Never paste codexHookHash's own output here.
func TestCodexHookHashMatchesRecordsCodexWrote(t *testing.T) {
	guard := "[ -x /Users/test/.local/bin/swrm ] || exit 2; /Users/test/.local/bin/swrm hook exec --cli codex --policy /Users/test/.config/swrm/store/hooks/policy.toml"
	if got := codexHookHash("pre_tool_use", nil, map[string]any{"type": "command", "command": guard, "timeout": 15}); got != "sha256:5648cf9230458421b9844248ba8851cd8b20a843a324cf6862099da03faeecd9" {
		t.Errorf("guard hash %s", got)
	}
	m := "startup|clear|compact"
	plugin := `CLAUDE_PLUGIN_ROOT=/Users/test/.config/swrm/store/plugins/superpowers "/Users/test/.config/swrm/store/plugins/superpowers/hooks/run-hook.cmd" session-start`
	if got := codexHookHash("session_start", &m, map[string]any{"type": "command", "command": plugin}); got != "sha256:7469dce3ae5179cb2b9e3cfa4dd3f0f57d2f1ccf5917bc29f79c76c9d73269a7" {
		t.Errorf("plugin hash %s", got)
	}
}

func TestUntrustedHooksFindsAGuardCodexWillSkip(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	spec := adapter.HooksSpec{ConfigPath: filepath.Join(dir, "hooks.json"), TrustConfig: filepath.Join(dir, "config.toml")}
	cmd := hookCommand("/bin/swrm", "codex", "/p.toml")
	hooksJSON := `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":` + jsonString(cmd) + `}]}],"Stop":[{"hooks":[{"type":"command","command":"mine"}]}]}}`
	if err := os.WriteFile(spec.ConfigPath, []byte(hooksJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := l.UntrustedHooks(spec)
	if err != nil || len(got) != 1 || got[0] != "PreToolUse" {
		t.Fatalf("no trust record: got %v %v", got, err)
	}
	hash := codexHookHash("pre_tool_use", nil, map[string]any{"type": "command", "command": cmd})
	trust := "[hooks.state.\"" + spec.ConfigPath + ":pre_tool_use:0:0\"]\ntrusted_hash = \"" + hash + "\"\n"
	if err := os.WriteFile(spec.TrustConfig, []byte(trust), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := l.UntrustedHooks(spec); err != nil || len(got) != 0 {
		t.Fatalf("trusted guard reported: %v %v", got, err)
	}
	stale := "[hooks.state.\"" + spec.ConfigPath + ":pre_tool_use:0:0\"]\ntrusted_hash = \"sha256:old\"\n"
	if err := os.WriteFile(spec.TrustConfig, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.UntrustedHooks(spec); len(got) != 1 {
		t.Fatalf("a changed guard must read as untrusted, got %v", got)
	}
}

func jsonString(s string) string {
	b, _ := encodeJSON(s)
	return string(b[:len(b)-1])
}

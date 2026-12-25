// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// hookCommand is the entry every generated hook config invokes. Ownership
// of an entry is recognized by its "hook exec --cli" substring — no
// schema-foreign marker keys needed. The policy path is pinned because the
// hook runs inside the vendor's environment, where a profile's $HOME would
// resolve a different store. Only exit 2 blocks the tool, so a binary that is
// missing, does not start or is killed has to end in it: the shell's own 126,
// 127 or 137 is a non-blocking error and would let the tool run unguarded.
func hookCommand(swrmBin, cliID, policyPath string) string {
	bin := shellQuote(swrmBin)
	return fmt.Sprintf("[ -x %s ] || exit 2; %s hook exec --cli %s --policy %s || exit 2", bin, bin, cliID, shellQuote(policyPath))
}

// PinnedHookBinary returns the swrm binary a hook command runs, for either
// the current form or an older one.
func PinnedHookBinary(command string) string {
	s := strings.TrimSpace(strings.TrimPrefix(command, "[ -x "))
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return b.String()
			}
			b.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case c == ' ':
			return b.String()
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// shellQuote leaves ordinary paths alone, so existing entries do not churn,
// and single-quotes anything a shell would split or expand.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:+@%=-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ErrHookBinaryNotAbsolute means no stable swrm path is known (npx, uvx, go run), so no hook is written.
var ErrHookBinaryNotAbsolute = errors.New("swrm binary path is not absolute")

func ownedHookEntry(command string) bool {
	return strings.Contains(command, "hook exec --cli")
}

// SyncHooks wires `swrm hook exec` into one CLI's hook config when the
// policy has rules, and removes the swrm entry when it doesn't. Foreign
// hook entries are never touched.
//
// Hook structure comes from the adapter's HooksSpec.Binding — the store
// never branches on the CLI ID, only on the descriptor the adapter
// declared.
func (l Layout) SyncHooks(cliID string, t adapter.ConfigTargets, swrmBin string, dryRun bool) (payload string, changed bool, diff string, err error) {
	err = retryVendor(func() error {
		payload, changed, diff, err = l.syncHooksOnce(cliID, t, swrmBin, dryRun)
		return err
	})
	return payload, changed, diff, err
}

func (l Layout) syncHooksOnce(cliID string, t adapter.ConfigTargets, swrmBin string, dryRun bool) (payload string, changed bool, diff string, err error) {
	if t.Hooks.ConfigPath == "" || t.Hooks.Contract == adapter.HooksNone {
		return "", false, "", nil
	}
	policy, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		return "", false, "", err
	}
	want := len(policy.Rules) > 0
	if want && !filepath.IsAbs(swrmBin) {
		return "", false, "", ErrHookBinaryNotAbsolute
	}

	beforeFile := ""
	doc := map[string]any{}
	if data, err := os.ReadFile(t.Hooks.ConfigPath); err == nil {
		beforeFile = string(data)
		if err := decodeJSON(data, &doc); err != nil {
			return "", false, "", fmt.Errorf("parse %s: %w", t.Hooks.ConfigPath, err)
		}
	} else if !os.IsNotExist(err) {
		return "", false, "", err
	}

	policyPath, err := filepath.Abs(l.HookPolicyPath())
	if err != nil {
		return "", false, "", err
	}
	cmd := hookCommand(swrmBin, cliID, policyPath)
	binding := t.Hooks.Binding
	if binding.RootKey == "" {
		// Adapters without a declared binding use the per-CLI defaults below; others get no hook entry.
		switch cliID {
		case "claude":
			binding = adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse", Matcher: "Bash|Monitor"}
		case "codex":
			binding = adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse"}
		case "antigravity":
			binding = adapter.HookBinding{RootKey: "swrm", Event: "PreToolUse", Matcher: "run_command"}
		default:
			return "", false, "", nil
		}
	}
	root := nestedMap(doc, binding.RootKey)
	mutated := upsertHookList(root, binding.Event, binding.Matcher, cmd, want)
	if !want && binding.RootKey == "swrm" {
		if len(root) == 0 {
			delete(doc, binding.RootKey)
		}
	}
	if want {
		payload = cmd
	}
	if !mutated {
		return payload, false, "", nil
	}
	data, err := encodeJSONLike([]byte(beforeFile), doc)
	if err != nil {
		return "", false, "", err
	}
	if dryRun {
		return payload, true, mcpDiff(t.Hooks.ConfigPath, beforeFile, string(data)), nil
	}
	if _, err := os.Stat(t.Hooks.ConfigPath); err == nil {
		if _, err := backup(l.BackupsDir(), t.Hooks.ConfigPath); err != nil {
			return "", false, "", err
		}
	}
	return payload, true, "", writeVendorFile(t.Hooks.ConfigPath, beforeFile, data, 0o644)
}

// nestedMap returns doc[key] as a map, creating it when absent.
func nestedMap(doc map[string]any, key string) map[string]any {
	if m, ok := doc[key].(map[string]any); ok {
		return m
	}
	m := map[string]any{}
	doc[key] = m
	return m
}

// upsertHookList ensures (or removes, when want=false) a swrm-owned entry
// in section[event], preserving all foreign entries. Returns whether the
// section changed. When removal empties the event list, the event key is
// dropped.
func upsertHookList(section map[string]any, event, matcher, command string, want bool) bool {
	raw, _ := section[event].([]any)
	var kept []any
	found := false
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		if entry != nil && entryOwned(entry) {
			// A group that also holds the user's own commands keeps them;
			// only swrm's command moves out into an entry of its own.
			if foreign := foreignHooks(entry); len(foreign) > 0 {
				split := map[string]any{}
				for k, v := range entry {
					split[k] = v
				}
				split["hooks"] = foreign
				kept = append(kept, split)
				continue
			}
			if found {
				continue // a duplicate would run the guard twice
			}
			found = true
			if want && entryMatches(entry, matcher, command) {
				kept = append(kept, item) // already correct
			} else if want {
				kept = append(kept, newHookEntry(matcher, command)) // stale — regenerate
			}
			continue
		}
		kept = append(kept, item)
	}
	if want && !found {
		kept = append(kept, newHookEntry(matcher, command))
	}

	before, _ := json.Marshal(raw)
	after, _ := json.Marshal(kept)
	if string(before) == string(after) {
		return false
	}
	if len(kept) == 0 {
		delete(section, event)
	} else {
		section[event] = kept
	}
	return true
}

func entryOwned(entry map[string]any) bool {
	inner, _ := entry["hooks"].([]any)
	for _, h := range inner {
		hm, _ := h.(map[string]any)
		if cmd, ok := hm["command"].(string); ok && ownedHookEntry(cmd) {
			return true
		}
	}
	return false
}

func foreignHooks(entry map[string]any) []any {
	inner, _ := entry["hooks"].([]any)
	var out []any
	for _, h := range inner {
		hm, _ := h.(map[string]any)
		if cmd, ok := hm["command"].(string); ok && ownedHookEntry(cmd) {
			continue
		}
		out = append(out, h)
	}
	return out
}

// entryMatches reports whether a swrm-owned entry is one swrm may leave as it
// is. Any other key or value can switch the guard off (async, if, a timeout it
// cannot finish in); statusMessage and additionalContextLimit cannot.
func entryMatches(entry map[string]any, matcher, command string) bool {
	if m, _ := entry["matcher"].(string); m != matcher {
		return false
	}
	for k := range entry {
		if k != "matcher" && k != "hooks" {
			return false
		}
	}
	inner, _ := entry["hooks"].([]any)
	if len(inner) != 1 {
		return false
	}
	hm, _ := inner[0].(map[string]any)
	for k, v := range hm {
		switch k {
		case "type", "command", "statusMessage", "additionalContextLimit":
		case "async":
			if v != false {
				return false
			}
		case "timeout":
			if _, isString := v.(string); isString {
				return false
			}
			if n, err := strconv.ParseFloat(fmt.Sprint(v), 64); err != nil || n < hookTimeout {
				return false
			}
		default:
			return false
		}
	}
	return hm["type"] == "command" && hm["command"] == command
}

const hookTimeout = 15

func newHookEntry(matcher, command string) map[string]any {
	entry := map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": hookTimeout}},
	}
	if matcher != "" {
		entry["matcher"] = matcher
	}
	return entry
}

// CurrentHookCommand returns the swrm-owned hook command string currently in path, or "".
func CurrentHookCommand(cliID string, t adapter.ConfigTargets) string {
	if t.Hooks.ConfigPath == "" || t.Hooks.Contract == adapter.HooksNone {
		return ""
	}
	data, err := os.ReadFile(t.Hooks.ConfigPath)
	if err != nil {
		return ""
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return ""
	}
	binding := t.Hooks.Binding
	if binding.RootKey == "" {
		switch cliID {
		case "claude":
			binding = adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse", Matcher: "Bash|Monitor"}
		case "codex":
			binding = adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse"}
		case "antigravity":
			binding = adapter.HookBinding{RootKey: "swrm", Event: "PreToolUse", Matcher: "run_command"}
		default:
			return ""
		}
	}
	root, ok := doc[binding.RootKey].(map[string]any)
	if !ok {
		return ""
	}
	raw, _ := root[binding.Event].([]any)
	// Every owned command is returned, one per line: more than one entry is
	// drift, and must not read as the single expected command.
	var cmds []string
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		if entry != nil && entryOwned(entry) {
			inner, _ := entry["hooks"].([]any)
			for _, h := range inner {
				hm, _ := h.(map[string]any)
				if cmd, ok := hm["command"].(string); ok && ownedHookEntry(cmd) {
					cmds = append(cmds, cmd)
				}
			}
		}
	}
	return strings.Join(cmds, "\n")
}

// pluginHookOwned recognises a hook swrm carried over from a plugin: its
// command sets CLAUDE_PLUGIN_ROOT to a plugin link inside the store.
func (l Layout) pluginHookOwned(command string) bool {
	rest, ok := strings.CutPrefix(command, "CLAUDE_PLUGIN_ROOT=")
	return ok && strings.HasPrefix(strings.TrimPrefix(rest, "'"), l.PluginsDir()+string(filepath.Separator))
}

// syncPluginHooks makes the plugin hooks in a CLI's hook file (Claude's
// schema, under "hooks") exactly want. Every other entry, the guard included,
// is left where it is.
func (l Layout) syncPluginHooks(path string, want []pluginHook, dryRun bool) (changed bool, diff string, err error) {
	err = retryVendor(func() error {
		changed, diff, err = l.syncPluginHooksOnce(path, want, dryRun)
		return err
	})
	return changed, diff, err
}

func (l Layout) syncPluginHooksOnce(path string, want []pluginHook, dryRun bool) (changed bool, diff string, err error) {
	beforeFile := ""
	doc := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		beforeFile = string(data)
		if err := decodeJSON(data, &doc); err != nil {
			return false, "", fmt.Errorf("parse %s: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return false, "", err
	} else if len(want) == 0 {
		return false, "", nil
	}
	root := nestedMap(doc, "hooks")
	if l.pluginHooksMatch(root, want) {
		return false, "", nil // already there; moving them would rewrite the file for nothing
	}
	before, _ := json.Marshal(root)
	for event, v := range root {
		raw, _ := v.([]any)
		var kept []any
		for _, item := range raw {
			entry, _ := item.(map[string]any)
			if entry == nil {
				kept = append(kept, item)
				continue
			}
			inner, _ := entry["hooks"].([]any)
			var rest []any
			for _, h := range inner {
				hm, _ := h.(map[string]any)
				if cmd, _ := hm["command"].(string); !l.pluginHookOwned(cmd) {
					rest = append(rest, h)
				}
			}
			switch {
			case len(rest) == len(inner):
				kept = append(kept, item)
			case len(rest) > 0:
				split := map[string]any{}
				for k, v := range entry {
					split[k] = v
				}
				split["hooks"] = rest
				kept = append(kept, split)
			}
		}
		if len(kept) == 0 {
			delete(root, event)
		} else {
			root[event] = kept
		}
	}
	for _, h := range want {
		list, _ := root[h.Event].([]any)
		root[h.Event] = append(list, pluginHookEntry(h))
	}
	if len(root) == 0 {
		delete(doc, "hooks")
	}
	after, _ := json.Marshal(root)
	if string(before) == string(after) {
		return false, "", nil
	}
	data, err := encodeJSONLike([]byte(beforeFile), doc)
	if err != nil {
		return false, "", err
	}
	if dryRun {
		return true, mcpDiff(path, beforeFile, string(data)), nil
	}
	if beforeFile != "" {
		if _, err := backup(l.BackupsDir(), path); err != nil {
			return false, "", err
		}
	}
	return true, "", writeVendorFile(path, beforeFile, data, 0o644)
}

func pluginHookEntry(h pluginHook) map[string]any {
	hook := map[string]any{"type": "command", "command": h.Command}
	if h.Timeout != nil {
		hook["timeout"] = h.Timeout
	}
	entry := map[string]any{"hooks": []any{hook}}
	if h.Matcher != "" {
		entry["matcher"] = h.Matcher
	}
	return entry
}

// pluginHooksMatch reports whether the plugin hooks in root are exactly want,
// each in an entry of its own, in want's order per event.
func (l Layout) pluginHooksMatch(root map[string]any, want []pluginHook) bool {
	cur := map[string][]any{}
	for event, v := range root {
		raw, _ := v.([]any)
		for _, item := range raw {
			entry, _ := item.(map[string]any)
			inner, _ := entry["hooks"].([]any)
			owned := 0
			for _, h := range inner {
				hm, _ := h.(map[string]any)
				if cmd, _ := hm["command"].(string); l.pluginHookOwned(cmd) {
					owned++
				}
			}
			switch {
			case owned == 0:
			case owned == len(inner):
				cur[event] = append(cur[event], entry)
			default:
				return false
			}
		}
	}
	wantBy := map[string][]any{}
	for _, h := range want {
		wantBy[h.Event] = append(wantBy[h.Event], pluginHookEntry(h))
	}
	a, errA := json.Marshal(cur)
	b, errB := json.Marshal(wantBy)
	return errA == nil && errB == nil && string(a) == string(b)
}

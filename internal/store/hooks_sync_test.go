// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

const claudeSettings = `{
  "fallbackModel": "claude-sonnet-4-6",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/Users/x/.claude/hooks/guard-conventions.sh"}]}
    ],
    "UserPromptSubmit": [
      {"hooks": [{"type": "command", "command": "/Users/x/.claude/hooks/usage-guard.sh", "timeout": 10}]}
    ]
  }
}`

func hooksTargets(path string) adapter.ConfigTargets {
	return adapter.ConfigTargets{Hooks: adapter.HooksSpec{
		ConfigPath: path, Contract: adapter.HooksExitCode,
	}}
}

func writeHookPolicy(t *testing.T, l Layout, body string) {
	t.Helper()
	if err := writeFileAtomic(l.HookPolicyPath(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSyncHooksClaudePreservesForeignEntries(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(target, []byte(claudeSettings), 0o644)

	_, changed, _, err := l.SyncHooks("claude", hooksTargets(target), "/usr/local/bin/swrm", false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected change")
	}
	var doc map[string]any
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if doc["fallbackModel"] != "claude-sonnet-4-6" {
		t.Error("sibling settings lost")
	}
	hooks := doc["hooks"].(map[string]any)
	pre := hooks["PreToolUse"].([]any)
	if len(pre) != 2 {
		t.Fatalf("PreToolUse entries = %d, want 2 (foreign + swrm)", len(pre))
	}
	if hooks["UserPromptSubmit"] == nil {
		t.Error("unrelated event dropped")
	}

	// Idempotent.
	_, changed, _, _ = l.SyncHooks("claude", hooksTargets(target), "/usr/local/bin/swrm", false)
	if changed {
		t.Error("second sync must be a no-op")
	}

	// Empty policy removes only the swrm entry.
	writeHookPolicy(t, l, "")
	_, changed, _, _ = l.SyncHooks("claude", hooksTargets(target), "/usr/local/bin/swrm", false)
	if !changed {
		t.Fatal("removal not applied")
	}
	doc = nil
	data, _ = os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	pre = doc["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 1 {
		t.Fatalf("foreign entry count = %d, want 1", len(pre))
	}
}

func TestSyncHooksAntigravityShape(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	target := filepath.Join(t.TempDir(), "hooks.json")
	_ = os.WriteFile(target, []byte(`{"guard-conventions":{"PreToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"~/.gemini/config/hooks/guard.sh"}]}]}}`), 0o644)

	_, changed, _, err := l.SyncHooks("antigravity", adapter.ConfigTargets{Hooks: adapter.HooksSpec{
		ConfigPath: target, Contract: adapter.HooksJSON,
	}}, "/usr/local/bin/swrm", false)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var doc map[string]any
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if doc["guard-conventions"] == nil {
		t.Error("foreign top-level hook section lost")
	}
	swrm := doc["swrm"].(map[string]any)
	pre := swrm["PreToolUse"].([]any)
	entry := pre[0].(map[string]any)
	if entry["matcher"] != "run_command" {
		t.Errorf("matcher = %v", entry["matcher"])
	}
}

func TestSyncHooksStaleBinaryPathIsRegenerated(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(target, []byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/old/path/swrm hook exec --cli claude"}]}]}}`), 0o644)

	_, changed, _, err := l.SyncHooks("claude", hooksTargets(target), "/new/swrm", false)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(target)
	if string(data) == "" || !json.Valid(data) {
		t.Fatal("invalid output")
	}
	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	pre := doc["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 1 {
		t.Fatalf("entries = %d, want 1 (stale replaced, not duplicated)", len(pre))
	}
	cmd := pre[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
	if want := hookCommand("/new/swrm", "claude", l.HookPolicyPath()); cmd != want {
		t.Errorf("command = %q, want %q", cmd, want)
	}
}

// Claude Code's Monitor tool runs a shell command too; an entry written for
// Bash alone is stale and must be regenerated, not left guarding half the tools.
func TestSyncHooksClaudeMatcherCoversMonitor(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	cmd := hookCommand("/bin/swrm", "claude", l.HookPolicyPath())
	entry, _ := json.Marshal(map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": cmd, "timeout": 15}}})
	_ = os.WriteFile(target, []byte(`{"hooks":{"PreToolUse":[`+string(entry)+`]}}`), 0o644)

	_, changed, _, err := l.SyncHooks("claude", hooksTargets(target), "/bin/swrm", false)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(target)
	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	pre := doc["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 1 || pre[0].(map[string]any)["matcher"] != "Bash|Monitor" {
		t.Errorf("PreToolUse = %v, want one entry matching Bash|Monitor", pre)
	}
}

func TestCurrentHookCommand(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	targets := hooksTargets(target)

	if got := CurrentHookCommand("claude", targets); got != "" {
		t.Errorf("expected empty before sync, got %q", got)
	}

	payload, _, _, err := l.SyncHooks("claude", targets, "/bin/swrm", false)
	if err != nil {
		t.Fatal(err)
	}

	current := CurrentHookCommand("claude", targets)
	if current != payload {
		t.Errorf("CurrentHookCommand = %q, want %q", current, payload)
	}
}

func TestSyncHooksCollapsesDuplicateOwnedEntries(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(target, []byte(`{"hooks":{"PreToolUse":[
		{"matcher":"Bash","hooks":[{"type":"command","command":"/tmp/go-build1/exe/swrm hook exec --cli claude"}]},
		{"matcher":"Bash","hooks":[{"type":"command","command":"/new/swrm hook exec --cli claude","timeout":15}]}]}}`), 0o644)
	targets := hooksTargets(target)
	if got := CurrentHookCommand("claude", targets); got == "/new/swrm hook exec --cli claude" {
		t.Error("doctor must not read duplicate owned hooks as in sync")
	}

	if _, _, _, err := l.SyncHooks("claude", targets, "/new/swrm", false); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if pre := doc["hooks"].(map[string]any)["PreToolUse"].([]any); len(pre) != 1 {
		t.Fatalf("entries = %d, want 1: the guard would run once per duplicate", len(pre))
	}
}

func TestHookCommandQuotesPaths(t *testing.T) {
	if got := hookCommand("/bin/swrm", "claude", "/p/policy.toml"); got != "[ -x /bin/swrm ] || exit 2; /bin/swrm hook exec --cli claude --policy /p/policy.toml || exit 2" {
		t.Errorf("plain paths changed: %q", got)
	}
	got := hookCommand("/Users/a b/it's/swrm", "claude", "/Users/a b/policy.toml")
	want := `[ -x '/Users/a b/it'\''s/swrm' ] || exit 2; '/Users/a b/it'\''s/swrm' hook exec --cli claude --policy '/Users/a b/policy.toml' || exit 2`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if !ownedHookEntry(got) {
		t.Error("quoted command must still be recognised as swrm-owned")
	}
}

// The hook runs inside the vendor's environment; a profile launch sets its
// own $HOME, so the generated command must carry the policy it was synced
// from rather than re-resolving the store there.
func TestSyncHooksPinsPolicyPath(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	cmd, _, _, err := l.SyncHooks("claude", hooksTargets(target), "/bin/swrm", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cmd, " --policy "+l.HookPolicyPath()+" || exit 2") || !filepath.IsAbs(l.HookPolicyPath()) {
		t.Errorf("command %q does not pin the absolute policy path %q", cmd, l.HookPolicyPath())
	}
}

// A vendor runs the hook through a shell, where a missing binary is exit 127
// and a non-blocking error: the tool would run unguarded. The command must
// turn that into the blocking exit 2.
func TestHookCommandFailsClosedWhenBinaryIsMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no such dir", "swrm")
	cmd := hookCommand(missing, "claude", "/p/policy.toml")
	err := exec.Command("sh", "-c", cmd).Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("missing binary: got %v, want exit 2", err)
	}
}

func TestSyncHooksRewritesOldFormOnce(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	policy, _ := filepath.Abs(l.HookPolicyPath())
	old := "/new/swrm hook exec --cli claude --policy " + policy
	_ = os.WriteFile(target, []byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"`+old+`"}]}]}}`), 0o644)
	targets := hooksTargets(target)

	_, changed, _, err := l.SyncHooks("claude", targets, "/new/swrm", false)
	if err != nil || !changed {
		t.Fatalf("first sync: changed=%v err=%v", changed, err)
	}
	if got := CurrentHookCommand("claude", targets); !strings.HasPrefix(got, "[ -x /new/swrm ] || exit 2; ") {
		t.Errorf("old form not rewritten: %q", got)
	}
	if _, changed, _, err := l.SyncHooks("claude", targets, "/new/swrm", false); err != nil || changed {
		t.Errorf("second sync: changed=%v err=%v", changed, err)
	}
}

func TestPinnedHookBinary(t *testing.T) {
	for cmd, want := range map[string]string{
		hookCommand("/bin/swrm", "claude", "/p"):            "/bin/swrm",
		hookCommand("/Users/a b/it's/swrm", "claude", "/p"): "/Users/a b/it's/swrm",
		"/old/swrm hook exec --cli claude":                  "/old/swrm",
		"'/a b/swrm' hook exec --cli claude":                "/a b/swrm",
	} {
		if got := PinnedHookBinary(cmd); got != want {
			t.Errorf("PinnedHookBinary(%q) = %q, want %q", cmd, got, want)
		}
	}
}

func TestSyncHooksWithoutRulesReturnsNoPayload(t *testing.T) {
	l := testLayout(t)
	target := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(target, []byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/bin/swrm hook exec --cli claude"}]}]}}`), 0o644)
	for range 2 {
		payload, _, _, err := l.SyncHooks("claude", hooksTargets(target), "/bin/swrm", false)
		if err != nil {
			t.Fatal(err)
		}
		if payload != "" {
			t.Errorf("payload = %q with no rules; the lock would record a phantom hook", payload)
		}
	}
}

// A profile's settings.json can hold a provider token in env; the dry-run
// diff around the hooks block is printed and pasted, so it must not carry it.
func TestSyncHooksDryRunDiffHidesEnvSecrets(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(target, []byte(`{"env":{"ANTHROPIC_AUTH_TOKEN":"sk-live-123456"},"hooks":{}}`), 0o644)
	_, _, diff, err := l.SyncHooks("claude", hooksTargets(target), "/usr/local/bin/swrm", true)
	if err != nil {
		t.Fatal(err)
	}
	if diff == "" || strings.Contains(diff, "sk-live-123456") {
		t.Fatalf("diff leaks the token or is empty:\n%s", diff)
	}
}

func TestSyncHooksKeepsForeignCommandSharingSwrmGroup(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(target, []byte(`{"big": 12345678901234567, "hooks": {"PreToolUse": [
  {"matcher": "Bash", "hooks": [
    {"type": "command", "command": "/old/swrm hook exec --cli claude"},
    {"type": "command", "command": "my-own-audit.sh && echo ok"}
  ]}
]}}`), 0o644)

	if _, _, _, err := l.SyncHooks("claude", hooksTargets(target), "/usr/local/bin/swrm", false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	for _, want := range []string{"my-own-audit.sh && echo ok", "12345678901234567", "/usr/local/bin/swrm hook exec --cli claude --policy "} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%q missing after sync:\n%s", want, data)
		}
	}
	if _, changed, _, _ := l.SyncHooks("claude", hooksTargets(target), "/usr/local/bin/swrm", false); changed {
		t.Error("second hook sync changed the file")
	}
}

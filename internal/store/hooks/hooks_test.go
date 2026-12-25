// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestExtractCommand(t *testing.T) {
	cases := []struct {
		name    string
		format  adapter.HookPayloadFormat
		payload string
		want    string
		wantOK  bool
	}{
		{
			name:    "claude plain string",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_name":"Bash","tool_input":{"command":"npm test"}}`,
			want:    "npm test", wantOK: true,
		},
		{
			name:    "codex argv with -lc wrapper takes element 2, never joins",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_name":"shell","tool_input":{"command":["bash","-lc","rm -rf /tmp/x"]}}`,
			want:    "rm -rf /tmp/x", wantOK: true,
		},
		{
			name:    "sh -c wrapper",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_input":{"command":["sh","-c","git push --force"]}}`,
			want:    "git push --force", wantOK: true,
		},
		{
			name:    "split login+command flags",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_input":{"command":["bash","-l","-c","dd if=/dev/zero"]}}`,
			want:    "dd if=/dev/zero", wantOK: true,
		},
		{
			name:    "bare argv joins",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_input":{"command":["git","push","--force"]}}`,
			want:    "git push --force", wantOK: true,
		},
		{
			name:    "shell running a script file is not unwrapped",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_input":{"command":["bash","deploy.sh"]}}`,
			want:    "bash deploy.sh", wantOK: true,
		},
		{
			name:    "a long flag containing c is not -c",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_input":{"command":["bash","--norc","deploy.sh"]}}`,
			want:    "bash --norc deploy.sh", wantOK: true,
		},
		{
			name:    "an option argument before -c",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_input":{"command":["bash","-o","pipefail","-c","rm -rf /tmp/x"]}}`,
			want:    "rm -rf /tmp/x", wantOK: true,
		},
		{
			name:    "antigravity CommandLine",
			format:  adapter.HookPayloadAntigravity,
			payload: `{"toolCall":{"name":"run_command","args":{"CommandLine":"mkfs.ext4 /dev/sda"}}}`,
			want:    "mkfs.ext4 /dev/sda", wantOK: true,
		},
		{
			name:    "antigravity non-command tool",
			format:  adapter.HookPayloadAntigravity,
			payload: `{"toolCall":{"name":"read_url_content","args":{"Url":"https://x"}}}`,
			wantOK:  false,
		},
		{
			name:    "claude non-bash tool",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_name":"Read","tool_input":{"file_path":"/etc/passwd"}}`,
			wantOK:  false,
		},
		{
			name:    "codex apply_patch carries a patch, not a shell command",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n*** Update File: a.ts\n@@\n     shutdown(code ?? 0);\n-    exit(1);\n+| flutter test | runs tests |\n*** End Patch"}}`,
			wantOK:  false,
		},
		{
			name:    "a tool merely named like apply_patch is still judged",
			format:  adapter.HookPayloadPreToolUse,
			payload: `{"tool_name":"apply_patch_shell","tool_input":{"command":"shutdown now"}}`,
			want:    "shutdown now", wantOK: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok, err := ExtractCommand(c.format, []byte(c.payload))
			if err != nil {
				t.Fatal(err)
			}
			if ok != c.wantOK || got != c.want {
				t.Errorf("got (%q, %v), want (%q, %v)", got, ok, c.want, c.wantOK)
			}
		})
	}
}

func writePolicy(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const testPolicy = `
[[rule]]
id = "block-destructive"
match = ["rm -rf /*", "dd if=*", "*mkfs*"]
decision = "deny"
message = "destructive command blocked"

[[rule]]
id = "ask-force-push"
match = ["git push --force*", "git push -f*"]
decision = "ask"
message = "force push needs confirmation"

[[rule]]
id = "allow-uv"
match = ["uv pip*"]
decision = "allow"

[[rule]]
id = "codex-only-deny"
match = ["cargo publish*"]
decision = "deny"
targets = ["codex"]
message = "no publishing from codex"
`

func TestEvaluate(t *testing.T) {
	p, err := Load(writePolicy(t, testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		cli, cmd string
		want     Decision
		rule     string
	}{
		{"claude", "rm -rf /home/user", Deny, "block-destructive"},
		{"claude", "dd if=/dev/zero of=/dev/sda", Deny, "block-destructive"},
		{"claude", "sudo mkfs.ext4 /dev/sda1", Deny, "block-destructive"},
		{"claude", "git push --force origin main", Ask, "ask-force-push"},
		{"claude", "uv pip install requests", Allow, ""},
		{"claude", "ls -la", Allow, ""},
		{"claude", "echo rm -rf", Allow, ""}, // no leading-* pattern — glob is whole-string
		{"codex", "cargo publish --dry-run", Deny, "codex-only-deny"},
		{"claude", "cargo publish --dry-run", Allow, ""}, // targeted rule skips other CLIs
	}
	for _, c := range cases {
		v := p.Evaluate(c.cli, c.cmd)
		if v.Decision != c.want {
			t.Errorf("%s %q: got %s (rule %s), want %s", c.cli, c.cmd, v.Decision, v.RuleID, c.want)
		}
	}
}

func TestMultiLineCommandsMatch(t *testing.T) {
	p, err := Load(writePolicy(t, testPolicy+`
[[rule]]
id = "regex-rm"
match = ["cd .*rm -rf .*"]
match_type = "regex"
decision = "deny"
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"echo hi\nsudo mkfs.ext4 /dev/sda1\n",
		"rm -rf /tmp/a\nls",
		"dd if=/dev/zero \\\nof=/dev/sda",
		"cd x\nrm -rf /",
	} {
		if v := p.Evaluate("claude", cmd); v.Decision != Deny {
			t.Errorf("Evaluate %q: got %s, want deny", cmd, v.Decision)
		}
	}
}

// A whole-string glob anchored at the start never sees a command that is not
// first in a list, so each segment of a compound command is checked too.
func TestCompoundCommandsMatchPerSegment(t *testing.T) {
	p, err := Load(writePolicy(t, testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	for cmd, want := range map[string]Decision{
		"echo hi && rm -rf /home":      Deny,
		"echo hi; rm -rf /home":        Deny,
		"echo hi\nrm -rf /home":        Deny,
		"true || git push --force":     Ask,
		"ls | git push -f origin main": Ask,
		"echo 'rm -rf /' is dangerous": Allow,
		"git status && git log --stat": Allow,
	} {
		if v := p.Evaluate("claude", cmd); v.Decision != want {
			t.Errorf("Evaluate %q: got %s, want %s", cmd, v.Decision, want)
		}
		if v := p.Explain("claude", cmd).Verdict; v.Decision != want {
			t.Errorf("Explain %q: got %s, want %s", cmd, v.Decision, want)
		}
	}
}

// Backgrounded commands and shell wrappers inside a segment must match rules too.
func TestNestedAndBackgroundedCommandsMatch(t *testing.T) {
	p, err := Load(writePolicy(t, testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	for cmd, want := range map[string]Decision{
		"sleep 1 & rm -rf /home":                 Deny,
		"echo $(rm -rf /home)":                   Deny,
		"echo `rm -rf /home`":                    Deny,
		"bash -c 'rm -rf /home'":                 Deny,
		`sh -lc "echo hi; git push --force"`:     Ask,
		"bash -o pipefail -c 'rm -rf /home'":     Deny,
		"/bin/zsh -c \"bash -c 'rm -rf /home'\"": Deny,
		"echo 'rm -rf /' is dangerous":           Allow,
		"ls 2>&1 | grep x":                       Allow,
	} {
		if v := p.Evaluate("claude", cmd); v.Decision != want {
			t.Errorf("Evaluate %q: got %s, want %s", cmd, v.Decision, want)
		}
		if v := p.Explain("claude", cmd).Verdict; v.Decision != want {
			t.Errorf("Explain %q: got %s, want %s", cmd, v.Decision, want)
		}
	}
}

func TestDenyBeatsAllowRegardlessOfOrder(t *testing.T) {
	p, err := Load(writePolicy(t, `
[[rule]]
id = "allow-git"
match = ["git *"]
decision = "allow"

[[rule]]
id = "deny-force"
match = ["git push --force*"]
decision = "deny"
message = "no"
`))
	if err != nil {
		t.Fatal(err)
	}
	if v := p.Evaluate("claude", "git push --force"); v.Decision != Deny {
		t.Errorf("precedence broken: got %s", v.Decision)
	}
}

func TestLoadRejectsBadPolicy(t *testing.T) {
	for name, body := range map[string]string{
		"bad decision": "[[rule]]\nmatch=[\"x\"]\ndecision=\"maybe\"",
		"bad regex":    "[[rule]]\nmatch=[\"[\"]\nmatch_type=\"regex\"\ndecision=\"deny\"",
		// A misspelled key would load as nothing and let everything through.
		"misspelled table": "[[rules]]\nmatch=[\"rm *\"]\ndecision=\"deny\"",
		"misspelled field": "[[rule]]\nmatch=[\"rm\\\\s\"]\nmatch_typ=\"regex\"\ndecision=\"deny\"",
	} {
		if _, err := Load(writePolicy(t, body)); err == nil {
			t.Errorf("%s: want load error", name)
		}
	}
}

func TestMissingPolicyIsEmptyAllow(t *testing.T) {
	p, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if v := p.Evaluate("claude", "anything"); v.Decision != Allow {
		t.Errorf("empty policy must allow, got %s", v.Decision)
	}
}

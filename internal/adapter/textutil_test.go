// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPickTitle(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want string
	}{
		{
			name: "skips commands and injected instructions",
			in: []string{
				"<command-name>/usage</command-name>",
				"# AGENTS.md instructions for /Users/test <INSTRUCTIONS>",
				"make the login form preserve its draft after a refresh",
			},
			want: "make the login form preserve its draft after a refresh",
		},
		{
			name: "skips tool output and system reminders",
			in: []string{
				"[tool result]",
				"<system-reminder>internal context</system-reminder>",
				"compare the two retry strategies",
			},
			want: "compare the two retry strategies",
		},
		{
			name: "normalizes whitespace",
			in:   []string{"  write   a   focused   regression\n\n test  "},
			want: "write a focused regression test",
		},
		{
			name: "uses summary",
			in:   []string{"<local-command-caveat summary=\"repair the cache\">noise</local-command-caveat>"},
			want: "repair the cache",
		},
		{
			name: "keeps a prompt that starts with a path",
			in:   []string{"/compact", "/Users/test/Downloads/api-1.json what is this"},
			want: "api-1.json what is this",
		},
		{
			name: "keeps a prompt that starts with markup or a bracket",
			in:   []string{"[ACME] connect the account", "<b>bold</b> idea"},
			want: "[ACME] connect the account",
		},
		{
			name: "skips a slash command with arguments",
			in:   []string{"/model opus", "<b>bold</b> idea"},
			want: "bold idea",
		},
		{
			name: "empty",
			in:   []string{"/model", "<system-reminder>noise</system-reminder>"},
			want: "(empty)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PickTitle(tt.in); got != tt.want {
				t.Fatalf("PickTitle(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestPickTitleTruncatesRunes(t *testing.T) {
	long := "repair " + strings.Repeat("ż", 80)
	if got := PickTitle([]string{long}); len([]rune(got)) > titleRunes {
		t.Fatalf("title has %d runes, want at most %d", len([]rune(got)), titleRunes)
	}
}

func TestCleanTitle(t *testing.T) {
	tests := []struct {
		name, in, want string
		prompt         bool
	}{
		{"file name rename", "Agent1-payments-tests.md", "Agent1 payments tests", false},
		{"agent slug", "fix-financial-line-coverage", "Fix financial line coverage", false},
		{"image placeholder", "Acmeworker [Image #1] rendering", "Acmeworker rendering", false},
		{"pasted placeholder", "[Pasted text #2 +40 lines] review this", "review this", true},
		{"leading path", "/Users/test/Downloads/acme_mcp_ultra_audit.md run the audit", "acme_mcp_ultra_audit.md run the audit", true},
		{"lone path", "/Users/test/Downloads/acme_mcp_ultra_audit.md", "Acme mcp ultra audit", true},
		{"date in a slug", "/Users/test/Downloads/acme_mcp_ultra_audit_2026-10-09_claude_code.md", "Acme mcp ultra audit 2026-10-09 claude code", true},
		{"markdown heading", "`# ACMEWORKER - Full Technical Audit`", "ACMEWORKER - Full Technical Audit", true},
		{"quote and bullet", "> - fix the login", "fix the login", true},
		{"openai key", "use sk-proj-abcdefghijklmnop to call it", "use … to call it", true},
		{"sentry token", "set sntrys_eyJpYXQiOjE3 in ci", "set … in ci", true},
		{"github token", "push with ghp_abcdefghijklmnopqrstuvwx", "push with …", true},
		{"jwt", "decode eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc please", "decode … please", true},
		{"long mixed token", "key AbCdEfGh12345678AbCdEfGh12345678xy now", "key … now", true},
		{"hex run", "commit 0123456789abcdef0123456789abcdef0123 broke it", "commit … broke it", true},
		{"email", "invite jan.kowalski@example.com to the repo", "invite … to the repo", true},
		{"npm spec is not an email", "upgrade react@18.2.0 and lodash@4.17.21", "upgrade react@18.2.0 and lodash@4.17.21", true},
		{"scp remote is not an email", "clone git@github.com:org/repo.git first", "clone git@github.com:org/repo.git first", true},
		{"email before a colon and a space", "mail jan@example.com: please", "mail …: please", true},
		{"aws access key", "use AKIAIOSFODNN7EXAMPLE to rotate", "use … to rotate", true},
		{"slack token", "post with xoxb-1234-abcd-efgh now", "post with … now", true},
		{"prefixed hex token", "key pplx-0123456789abcdef0123456789abcdef0123 here", "key … here", true},
		{"underscore prefixed hex token", "key dop_v1_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef here", "key … here", true},
		{"leading comment slashes stay", "// fix the parser", "// fix the parser", true},
		{"terminal sequences", "fix \x1b]52;c;AAAA\x07the \x1b[2Kbug\r", "fix the bug", true},
		{"keeps lowercase long slug words", "rename acme_mcp_ultra_audit_2026-10-09_claude_code now", "rename acme_mcp_ultra_audit_2026-10-09_claude_code now", true},
		{"first sentence of a long prompt", "Fix the flaky login test in CI. It fails one run in five and only on Linux runners with the race detector", "Fix the flaky login test in CI", true},
		{"keeps question mark", "Why does the cache rebuild on every start? It should only rebuild when the version changes really", "Why does the cache rebuild on every start?", true},
		{"short prompt keeps its sentences", "Fix it. Then test.", "Fix it. Then test", true},
		{"word boundary cut", "investigate why the session browser shows raw command names instead of the titles people expect", "investigate why the session browser shows raw command names…", true},
		{"trailing colon", "Plan for the following:", "Plan for the following", true},
		{"stored title keeps sentences", "Fix it. Then test everything in the repository thoroughly please now", "Fix it. Then test everything in the repository thoroughly…", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanTitle(tt.in, tt.prompt); got != tt.want {
				t.Fatalf("cleanTitle(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestStripControls(t *testing.T) {
	for in, want := range map[string]string{
		"a\x1b]52;c;SGVsbG8=\x07b":    "ab",
		"a\x1b]52;c;SGVsbG8=\x1b\\b":  "ab",
		"x\x1b[2Ky\rz\x00w\x7f":       "xyzw",
		"c1\u0085\u009dd":             "c1d",
		"keep\ttabs\nand lines é 日本":  "keep\ttabs\nand lines é 日本",
		"unterminated \x1b]52;c;AAAA": "unterminated ",
	} {
		if got := StripControls(in); got != want {
			t.Errorf("StripControls(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanTitleCapsItsInputOnARuneBoundary(t *testing.T) {
	got := cleanTitle(strings.Repeat("ż", 5000), true)
	if !utf8.ValidString(got) || len([]rune(got)) > titleRunes {
		t.Fatalf("cleanTitle of a long input = %q", got)
	}
}

func TestPluginListIsNoise(t *testing.T) {
	for _, s := range []string{
		"Here is a list of plugins that are available but not installed.\n\n- Airtable",
		"<recommended_plugins>\nHere is a list of plugins that are available but not installed.</recommended_plugins><environment_context></environment_context>",
	} {
		if !IsNoisePrompt(s) {
			t.Errorf("IsNoisePrompt(%q) = false", s)
		}
	}
}

func TestHandoffTitleReadsLegacyPromptSeeds(t *testing.T) {
	tests := []struct{ in, want string }{
		{`Continue a Antigravity conversation (projects). The full handoff is in /Users/test/.config/swrm/handoff/antigravity-c498.md — read it first. Original task: "wire the \"export\" button". Last request: "ship it".`, `wire the "export" button`},
		{"Continue a Antigravity conversation (projects). The full handoff is in /Users/test/.config/swrm/handoff/antigravity-c498.md — read it first.", "Handoff: Antigravity"},
		{"Read /Users/test/.config/swrm/handoff/antigravity-c4980704-17b5.md — it is the transcript of a prior conversation. Continue from where it left off.", "Handoff: antigravity"},
		{"Read /Users/test/.config/swrm/handoff/claude-5ca058d3.md — the last 20 turns. Continue from where it left off.", "Handoff: claude"},
	}
	for _, tt := range tests {
		if got := PickTitle([]string{tt.in}); got != tt.want {
			t.Errorf("PickTitle(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if got := ExplicitTitle("Read /Users/test/.config/swrm/handoff/antigravity-c4980704-17b5.md — it is the transcript"); got != "Handoff: antigravity" {
		t.Errorf("stored legacy seed = %q", got)
	}
	if got := PickTitle([]string{"Read /tmp/notes/note.md and reply with only the secret word."}); got != "Read /tmp/notes/note.md and reply with only the secret word" {
		t.Errorf("ordinary Read prompt = %q", got)
	}
}

func TestIsNoisePromptTeammateMessages(t *testing.T) {
	for _, s := range []string{
		`<teammate-message teammate_id="lead">do it</teammate-message>`,
		"Another Claude session sent a message: hello",
	} {
		if !IsNoisePrompt(s) {
			t.Errorf("IsNoisePrompt(%q) = false", s)
		}
	}
	if IsNoisePrompt("please fix the teammate-message parser") {
		t.Error("ordinary prompt flagged as noise")
	}
}

func TestHandoffTitleNamesASeededSessionAfterTheOriginal(t *testing.T) {
	seed := HandoffPrefix + "Codex CLI: fix the flaky e2e test\nThis conversation started in Codex CLI."
	if got := PickTitle([]string{seed, "later prompt"}); got != "fix the flaky e2e test" {
		t.Fatalf("PickTitle = %q", got)
	}
	for _, s := range []string{"Handoff from nowhere", "Handoff from x: ", "handoff from x: y", "please handle the Handoff from x: y"} {
		if title, ok := HandoffTitle(s); ok {
			t.Errorf("HandoffTitle(%q) = %q, want none", s, title)
		}
	}
}

func TestShortModelDropsTheVendorPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"claude-sonnet-4-5-20250929": "sonnet-4-5-20250929",
		"openai/gpt-5":               "gpt-5",
		"glm-4.6":                    "glm-4.6",
	} {
		if got := ShortModel(in); got != want {
			t.Errorf("ShortModel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNoiseAndTitleEdgeCases(t *testing.T) {
	for _, s := range []string{"/tmp is full, why does df lie", "/Users test broke my shell", "<div>"} {
		if IsNoisePrompt(s) {
			t.Errorf("%q is a real prompt, classified as noise", s)
		}
	}
	for _, s := range []string{"/model", "/compact keep the tests", "<system-reminder>", "<command-name>"} {
		if !IsNoisePrompt(s) {
			t.Errorf("%q should be noise", s)
		}
	}
	if got := PickTitle([]string{`build(summary="abc", x=1)`}); got == "abc" {
		t.Errorf("title taken from a mid-prompt summary=: %q", got)
	}
}

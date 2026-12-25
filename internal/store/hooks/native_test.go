// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestNativePattern(t *testing.T) {
	const claude, codex, agy = adapter.PermissionsClaude, adapter.PermissionsCodex, adapter.PermissionsAgy
	for _, c := range []struct {
		format adapter.PermissionsFormat
		dec    Decision
		pat    string
		want   string // entries joined by " + "; "" when only the hook can carry it
	}{
		{claude, Deny, "wipefs *", "Bash(wipefs *)"},
		{claude, Deny, "reboot", "Bash(reboot)"},
		{claude, Deny, "pip install*", "Bash(pip install*)"},
		{claude, Deny, "dd *of=/dev/sd*", "Bash(dd *of=/dev/sd*)"},
		{claude, Ask, "git push * -f *", "Bash(git push * -f *) + Bash(git push * -f)"},
		{claude, Allow, "git log * main", "Bash(git log * main)"},
		{claude, Allow, "git *", "Bash(git *)"},
		{claude, Allow, "git * main", ""},
		{claude, Deny, "git * main", "Bash(git * main)"},
		{claude, Deny, "*", ""},
		{claude, Deny, "* *", ""},
		{claude, Deny, "**", ""},
		{claude, Deny, "?", ""},
		{claude, Allow, "*", ""},
		{claude, Deny, "git push * *", ""},
		{claude, Deny, "mkfs:*", ""},
		{claude, Deny, "npm run a:*", ""},
		{claude, Deny, "command:rm *", ""},
		{claude, Deny, "run_in_background : true", ""},
		{claude, Deny, "npm run a:b *", "Bash(npm run a:b *)"},
		{claude, Deny, "rm -r?", ""},
		{claude, Deny, "echo (x) *", ""},
		{claude, Deny, `find \*`, ""},
		{claude, Deny, "a && b *", ""},
		{claude, Deny, "a | b", ""},
		{claude, Deny, "echo * > /dev/*", ""},
		{claude, Deny, "echo `x` *", ""},
		{claude, Deny, "timeout 5 *", ""},
		{claude, Deny, "FOO=1 make *", ""},
		{claude, Deny, " rm *", ""},

		{codex, Deny, "gh repo delete *", "gh repo delete"},
		{codex, Ask, "gh api --method=DELETE *", "gh api --method=DELETE"},
		{codex, Deny, "reboot", "reboot"},
		{codex, Deny, "pip install*", ""},
		{codex, Deny, "dd *of=/dev/sd*", ""},
		{codex, Deny, "*", ""},
		{codex, Deny, " *", ""},
		{codex, Deny, `git commit -m "a b" *`, ""},
		{codex, Deny, "echo $HOME *", ""},
		{codex, Deny, "ls ~/x *", ""},
		{codex, Deny, "echo zażółć *", ""},
		{codex, Deny, "FOO=1 make *", ""},
		{codex, Deny, "a && b", ""},
		{codex, Deny, "zsh *", ""},
		{codex, Deny, "/bin/bash -c *", ""},
		{codex, Allow, "ls *", ""},

		{agy, Deny, "gh repo delete *", "command(gh repo delete)"},
		{agy, Ask, "git stash", "command(git stash)"},
		{agy, Allow, "git status *", "command(git status)"},
		{agy, Allow, "git status", ""},
		{agy, Deny, "pip install*", ""},
		{agy, Deny, "*", ""},
		{agy, Deny, "regex:git .*", ""},
		{agy, Deny, "regex:git *", ""},
	} {
		entries, why := NativePattern(c.format, Rule{ID: "r", Decision: c.dec}, c.pat)
		var got []string
		for _, e := range entries {
			got = append(got, e.Text)
			if e.Decision != c.dec || e.Message == "" {
				t.Errorf("%q: entry %+v", c.pat, e)
			}
		}
		if s := strings.Join(got, " + "); s != c.want || (why == "") != (c.want != "") {
			t.Errorf("format %d %s %q = %q (why %q), want %q", c.format, c.dec, c.pat, s, why, c.want)
		}
	}
	if _, why := NativePattern(claude, Rule{ID: "r", Decision: Deny, MatchType: "regex"}, "rm"); why == "" {
		t.Error("a regex was translated")
	}
}

func TestNativeMergesTargetsAndDecisions(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "ask", Decision: Ask, Match: []string{"git push *", "halt"}},
		Rule{ID: "deny", Decision: Deny, Match: []string{"git push *", "halt *", "alone"}},
		Rule{ID: "oc", Decision: Deny, Match: []string{"yarn *"}, Targets: []string{"opencode"}},
		Rule{ID: "re", Decision: Deny, MatchType: "regex", Match: []string{"x.*"}},
	)
	n := p.Native("codex", adapter.PermissionsCodex)
	var got []string
	for _, e := range n.Entries {
		got = append(got, string(e.Decision)+" "+e.Text)
	}
	if want := []string{"deny git push", "deny halt", "deny alone"}; !slices.Equal(got, want) {
		t.Errorf("entries = %q, want %q", got, want)
	}
	if !slices.Equal(n.Wider, []string{"alone"}) {
		t.Errorf("wider = %q", n.Wider)
	}
	if len(n.HookOnly) != 1 || n.HookOnly[0].RuleID != "re" {
		t.Errorf("hook only = %+v", n.HookOnly)
	}
}

func TestAllowEntries(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "a", Decision: Allow, Match: []string{"ls *", "rm *", "*", "ls *"}},
		Rule{ID: "d", Decision: Deny, Match: []string{"rm *"}},
		Rule{ID: "c", Decision: Allow, Match: []string{"npm *"}, Targets: []string{"claude"}},
	)
	got, skipped := p.AllowEntries("opencode")
	if !slices.Equal(got, []string{"ls *"}) || !slices.Equal(skipped, []string{"*"}) {
		t.Errorf("allows = %q skipped = %q", got, skipped)
	}
}

func TestNativeSummary(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "w", Decision: Deny, Match: []string{"wipefs *"}},
		Rule{ID: "re", Decision: Deny, MatchType: "regex", Match: []string{"halt.*"}},
	)
	claude := adapter.ConfigTargets{Hooks: adapter.HooksSpec{Contract: adapter.HooksExitCode}, Permissions: adapter.PermissionsSpec{Path: "x", Format: adapter.PermissionsClaude}}
	oc := adapter.ConfigTargets{Hooks: adapter.HooksSpec{Contract: adapter.HooksPermissionMap}}
	for _, c := range []struct {
		cli  string
		t    adapter.ConfigTargets
		cmd  string
		want string
	}{
		{"claude", claude, "wipefs /x", "native in claude: Bash(wipefs *)"},
		{"claude", claude, "halt now", "hook only"},
		{"claude", claude, "ls", ""},
		{"opencode", oc, "wipefs /x", "native only"},
		{"cursor", adapter.ConfigTargets{}, "wipefs /x", ""},
	} {
		got := p.NativeSummary(c.cli, c.t, p.ExplainFor(c.cli, c.t.Hooks.Contract, c.cmd))
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s %q: %q, want %q", c.cli, c.cmd, got, c.want)
		}
	}
}

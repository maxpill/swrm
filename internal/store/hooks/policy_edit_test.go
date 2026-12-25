// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"os"
	"strings"
	"testing"
)

func fixturePolicy(t *testing.T) *Policy {
	t.Helper()
	p := &Policy{}
	for _, r := range []Rule{
		{ID: "no-rm-rf", Decision: Deny, Match: []string{"rm -rf *", "rm -fr *"}},
		{ID: "curl-ask", Decision: Ask, Match: []string{"curl *"}},
		{ID: "codex-only", Decision: Deny, Match: []string{"dangerous *"}, Targets: []string{"codex"}},
		{ID: "git-ok", Decision: Allow, Match: []string{"git *"}},
		{ID: "regexy", Decision: Ask, MatchType: "regex", Match: []string{`sudo\s+.*`}},
	} {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// Explain must never disagree with Evaluate. Evaluate is the hook hot path and
// stays untouched; Explain is what the authoring surface shows. Two evaluators
// that can drift would let swrm promise one thing and enforce another.
func TestExplainAgreesWithEvaluate(t *testing.T) {
	p := fixturePolicy(t)
	commands := []string{
		"rm -rf /", "rm -fr /tmp/x", "curl https://example.com", "ls -la",
		"dangerous thing", "git status", "sudo reboot", "", "rm -r /",
		"echo curl", "curl", "RM -RF /",
	}
	for _, cli := range []string{"claude", "codex", "opencode"} {
		for _, cmd := range commands {
			want := p.Evaluate(cli, cmd)
			got := p.Explain(cli, cmd).Verdict
			if got.Decision != want.Decision || got.RuleID != want.RuleID {
				t.Errorf("cli=%s cmd=%q: Explain gave %+v, Evaluate gave %+v", cli, cmd, got, want)
			}
		}
	}
}

func TestExplainRecordsWhyARuleWasSkipped(t *testing.T) {
	p := fixturePolicy(t)
	tr := p.Explain("claude", "dangerous thing")
	var found bool
	for _, st := range tr.Steps {
		if st.RuleID == "codex-only" {
			found = true
			if !strings.Contains(st.Skipped, "codex") {
				t.Errorf("skip reason = %q, want it to name the target mismatch", st.Skipped)
			}
		}
	}
	if !found {
		t.Error("a rule excluded by targets was omitted from the trace entirely")
	}
	if tr.Verdict.Decision != Allow {
		t.Errorf("verdict = %v, want allow — the deny rule targets codex only", tr.Verdict.Decision)
	}
}

func TestExplainNamesTheMatchingPattern(t *testing.T) {
	p := fixturePolicy(t)
	tr := p.Explain("claude", "rm -fr /tmp/x")
	if !strings.Contains(tr.Summary(), "rm -fr *") {
		t.Errorf("summary = %q, want the second pattern named", tr.Summary())
	}
}

// Deny beats ask beats allow. A command matching both must report the deny.
func TestExplainHonoursTierPrecedence(t *testing.T) {
	p := &Policy{}
	if err := p.Add(Rule{ID: "allow-all", Decision: Allow, Match: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	if err := p.Add(Rule{ID: "deny-rm", Decision: Deny, Match: []string{"rm *"}}); err != nil {
		t.Fatal(err)
	}
	if got := p.Explain("claude", "rm x").Verdict; got.RuleID != "deny-rm" {
		t.Errorf("verdict = %+v, want the deny rule to win", got)
	}
}

// Duplicate ids are rejected: Evaluate would otherwise silently pick one, so an edit to a rule could have no effect.
func TestValidateRejectsDuplicateIDs(t *testing.T) {
	p := &Policy{Rules: []Rule{
		{ID: "same", Decision: Deny, Match: []string{"a"}},
		{ID: "same", Decision: Allow, Match: []string{"b"}},
	}}
	err := p.Validate()
	if err == nil {
		t.Fatal("two rules with one id were accepted")
	}
	if !strings.Contains(err.Error(), "same") {
		t.Errorf("error = %v, want it to name the duplicated id", err)
	}
}

func TestValidateRejectsUnusableRules(t *testing.T) {
	for name, r := range map[string]Rule{
		"no id":         {Decision: Deny, Match: []string{"x"}},
		"no decision":   {ID: "a", Match: []string{"x"}},
		"bad decision":  {ID: "a", Decision: "maybe", Match: []string{"x"}},
		"no patterns":   {ID: "a", Decision: Deny},
		"bad matchtype": {ID: "a", Decision: Deny, MatchType: "fuzzy", Match: []string{"x"}},
		"bad regex":     {ID: "a", Decision: Deny, MatchType: "regex", Match: []string{"("}},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Add replaces rather than duplicating, so editing a rule by id works.
func TestAddReplacesARuleWithTheSameID(t *testing.T) {
	p := fixturePolicy(t)
	before := len(p.Rules)
	if err := p.Add(Rule{ID: "curl-ask", Decision: Deny, Match: []string{"curl *"}}); err != nil {
		t.Fatal(err)
	}
	if len(p.Rules) != before {
		t.Errorf("rule count went %d → %d; Add should have replaced", before, len(p.Rules))
	}
	if r, _ := p.ByID("curl-ask"); r.Decision != Deny {
		t.Errorf("decision = %v, want the replacement to stick", r.Decision)
	}
}

func TestRemoveByID(t *testing.T) {
	p := fixturePolicy(t)
	if !p.RemoveByID("curl-ask") {
		t.Fatal("RemoveByID reported nothing removed")
	}
	if _, ok := p.ByID("curl-ask"); ok {
		t.Error("the rule is still there")
	}
	if p.RemoveByID("curl-ask") {
		t.Error("removing a missing rule reported success")
	}
}

// A policy swrm writes must be one it can read back, or authoring produces
// files that fail at hook time.
func TestEncodedPolicyRoundTrips(t *testing.T) {
	p := fixturePolicy(t)
	data, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/policy.toml"
	if err := writeFile(path, data); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatalf("swrm wrote a policy it cannot load: %v", err)
	}
	if len(back.Rules) != len(p.Rules) {
		t.Fatalf("round trip kept %d of %d rules", len(back.Rules), len(p.Rules))
	}
	for _, want := range p.Rules {
		got, ok := back.ByID(want.ID)
		if !ok {
			t.Errorf("rule %q did not survive", want.ID)
			continue
		}
		if got.Decision != want.Decision || strings.Join(got.Match, "|") != strings.Join(want.Match, "|") {
			t.Errorf("rule %q came back as %+v, want %+v", want.ID, got, want)
		}
	}
}

func writeFile(path string, data []byte) error { return os.WriteFile(path, data, 0o644) }

// A rule written for the bare command must also catch it behind a prefix word,
// an assignment, a path, a wrapper or odd whitespace — and Explain must agree.
func TestWrappedCommandsAreMatched(t *testing.T) {
	p := &Policy{}
	for _, r := range []Rule{
		{ID: "no-rm", Decision: Deny, Match: []string{"rm -rf /*"}},
		{ID: "git-ok", Decision: Allow, Match: []string{"git status*"}},
	} {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	denied := []string{
		"sudo rm -rf /", "sudo -u root rm -rf /", "env X=1 rm -rf /", "FOO=1 rm -rf /",
		"nohup rm -rf /", "time rm -rf /", "command rm -rf /", "exec rm -rf /",
		"/bin/rm -rf /", `\rm -rf /`, "xargs rm -rf /", "xargs -n 1 rm -rf /",
		`eval "rm -rf /"`, "sudo bash -c 'rm -rf /'", "bash -c 'rm -rf /' x",
		`bash <<< "rm -rf /"`, "if true; then rm -rf /; fi", "{ rm -rf /; }",
		"! rm -rf /", "rm  -rf /", "rm\t-rf /", "rm \\\n-rf /",
		"sudo env A=b nohup /usr/bin/rm -rf /",
	}
	for _, cmd := range denied {
		if v := p.Evaluate("claude", cmd); v.Decision != Deny {
			t.Errorf("Evaluate %q: got %s, want deny", cmd, v.Decision)
		}
		if v := p.Explain("claude", cmd).Verdict; v.Decision != Deny {
			t.Errorf("Explain %q: got %s, want deny", cmd, v.Decision)
		}
	}
	for _, cmd := range []string{"echo rm -rf /", "ls /bin/rm", "git status", "sudo git status"} {
		if v := p.Evaluate("claude", cmd); v.Decision != Allow {
			t.Errorf("Evaluate %q: got %s, want allow", cmd, v.Decision)
		}
	}
	if v := p.Evaluate("claude", "sudo git status"); v.RuleID == "git-ok" {
		t.Errorf("an allow rule must not widen through a prefix word, got %+v", v)
	}
}

func TestValidateRejectsUnknownTargets(t *testing.T) {
	r := Rule{ID: "x", Decision: Deny, Match: []string{"rm *"}, Targets: []string{"claud"}}
	if err := r.Validate(); err == nil {
		t.Fatal("typo in targets accepted")
	}
	r.Targets = []string{"claude", "codex"}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

// Ways of running a denied command that normalization must see through. Each
// of these ran `rm -rf /` while Evaluate said allow.
func TestDenyRulesSeeThroughShellSyntax(t *testing.T) {
	p := &Policy{}
	for _, r := range []Rule{
		{ID: "no-rm", Decision: Deny, Match: []string{"rm -rf /*"}},
		{ID: "git-ok", Decision: Allow, Match: []string{"git status*"}},
	} {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	denied := []string{
		">/dev/null rm -rf /", "2>/dev/null rm -rf /", "> /dev/null rm -rf /", "2>&1 rm -rf /",
		"sudo -Eu root rm -rf /", "sudo -uroot rm -rf /", "sudo --user root rm -rf /", "sudo --user=root rm -rf /",
		"env --chdir /tmp rm -rf /", "env -C /tmp rm -rf /", "xargs --max-args 1 rm -rf /", "sudo -- rm -rf /",
		`X="a b" rm -rf /`, `X='a b' Y=2 rm -rf /`,
		`bash -c $'rm -rf /'`, `eval $'rm -rf /'`,
		"timeout 5 rm -rf /", "timeout -s KILL 5 rm -rf /", "setsid rm -rf /", "stdbuf -oL rm -rf /",
		"ionice -c 3 rm -rf /", "chrt 10 rm -rf /", "flock /tmp/l rm -rf /", "caffeinate -i rm -rf /",
		`r""m -rf /`, `/bin/"rm" -rf /`, `'rm' -rf /`, "RM -rf /", "/BIN/RM -rf /",
		strings.Repeat("eval ", 20) + "rm -rf /",
	}
	for _, cmd := range denied {
		if v := p.Evaluate("claude", cmd); v.Decision != Deny {
			t.Errorf("Evaluate %q: got %s, want deny", cmd, v.Decision)
		}
		if v := p.Explain("claude", cmd).Verdict; v.Decision != Deny {
			t.Errorf("Explain %q: got %s, want deny", cmd, v.Decision)
		}
	}
	for _, cmd := range []string{"echo rm -rf /", "git status", "timeout 5 git status", "ls -la > /tmp/rm -rf"} {
		if v := p.Evaluate("claude", cmd); v.Decision == Deny {
			t.Errorf("Evaluate %q: denied, want allow", cmd)
		}
	}
	if v := p.Evaluate("claude", "GIT status"); v.RuleID == "git-ok" {
		t.Errorf("an allow rule must stay case-sensitive and raw, got %+v", v)
	}
}

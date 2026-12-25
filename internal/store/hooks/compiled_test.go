// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"regexp"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

const compiledPolicy = `
[[rule]]
id = "fs"
decision = "deny"
match = ["mkfs*", "dd *of=/dev/sd*"]

[[rule]]
id = "push"
decision = "ask"
match_type = "regex"
match = ['git( -c [^ ]+)* push( [^;&|\n]*)? (-[A-Za-z]*f[A-Za-z]*|--force)( [^;&|\n]*)?']

[[rule]]
id = "status"
decision = "allow"
match = ["git status*"]
`

// Parse keeps the matchers it compiles to validate patterns; Evaluate and Explain read them rather than compiling again.
func TestEvaluateAndExplainUseThePatternsParseCompiled(t *testing.T) {
	p, err := Parse([]byte(compiledPolicy))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range p.Rules {
		for _, pat := range r.Match {
			if p.compiled[matchKey(pat, r.MatchType)] == nil {
				t.Fatalf("Parse did not keep the matcher for %q", pat)
			}
		}
	}
	p.compiled[matchKey("mkfs*", "")] = regexp.MustCompile(`(?s)^(?:kept)$`)
	if v := p.Evaluate("claude", "kept"); v.RuleID != "fs" {
		t.Errorf("Evaluate compiled the pattern again: %+v", v)
	}
	if tr := p.Explain("claude", "kept"); tr.Verdict.RuleID != "fs" {
		t.Errorf("Explain compiled the pattern again: %+v", tr.Verdict)
	}
	if tr := p.Clone().ExplainFor("opencode", adapter.HooksPermissionMap, "kept"); tr.Verdict.RuleID != "fs" {
		t.Errorf("a clone lost the kept matchers: %+v", tr.Verdict)
	}
	if err := p.Add(Rule{ID: "later", Decision: Ask, Match: []string{"later *"}}); err != nil {
		t.Fatal(err)
	}
	if v := p.Evaluate("claude", "later on"); v.RuleID != "later" {
		t.Errorf("a rule added after Parse did not match: %+v", v)
	}
}

func BenchmarkParseAndEvaluate(b *testing.B) {
	data := []byte(compiledPolicy)
	for b.Loop() {
		p, err := Parse(data)
		if err != nil {
			b.Fatal(err)
		}
		p.Evaluate("claude", "ls -la")
	}
}

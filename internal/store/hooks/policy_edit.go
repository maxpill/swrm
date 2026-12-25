// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
)

// knownTargets are the CLI ids a rule may name; a typo would otherwise scope the rule to nothing.
var knownTargets = []string{"claude", "codex", "opencode", "antigravity", "cursor"}

// Validate checks one rule.
func (r Rule) Validate() error { return r.validate(nil) }

// validate is Validate, adding each compiled pattern to into when it is not nil.
func (r Rule) validate(into map[string]*regexp.Regexp) error {
	if r.ID == "" {
		return fmt.Errorf("a rule needs an id")
	}
	if r.Decision != Deny && r.Decision != Ask && r.Decision != Allow {
		return fmt.Errorf("rule %q: decision must be deny, ask or allow, not %q", r.ID, r.Decision)
	}
	if r.MatchType != "" && r.MatchType != "glob" && r.MatchType != "regex" {
		return fmt.Errorf("rule %q: match_type must be glob or regex, not %q", r.ID, r.MatchType)
	}
	if len(r.Match) == 0 {
		return fmt.Errorf("rule %q: needs at least one pattern to match", r.ID)
	}
	for _, t := range r.Targets {
		if !slices.Contains(knownTargets, t) {
			return fmt.Errorf("rule %q: unknown target %q (known: %s)", r.ID, t, strings.Join(knownTargets, ", "))
		}
	}
	for _, pat := range r.Match {
		re, err := compile(pat, r.MatchType)
		if err != nil {
			return fmt.Errorf("rule %q: pattern %q: %w", r.ID, pat, err)
		}
		if into != nil {
			into[matchKey(pat, r.MatchType)] = re
		}
	}
	return nil
}

// Validate checks the whole policy, including duplicate ids.
// Evaluate would silently pick one of two rules with the same id, so an edit could have no effect.
func (p *Policy) Validate() error {
	_, err := p.validate()
	return err
}

// validate is Validate, returning every pattern compiled.
func (p *Policy) validate() (map[string]*regexp.Regexp, error) {
	compiled := map[string]*regexp.Regexp{}
	seen := map[string]bool{}
	for _, r := range p.Rules {
		if err := r.validate(compiled); err != nil {
			return nil, err
		}
		if seen[r.ID] {
			return nil, fmt.Errorf("two rules share the id %q; ids have to be unique or one silently wins", r.ID)
		}
		seen[r.ID] = true
	}
	return compiled, nil
}

// ByID finds a rule.
func (p *Policy) ByID(id string) (Rule, bool) {
	for _, r := range p.Rules {
		if r.ID == id {
			return r, true
		}
	}
	return Rule{}, false
}

// Add appends a rule, or replaces the one with the same id.
func (p *Policy) Add(r Rule) error {
	if err := r.Validate(); err != nil {
		return err
	}
	for i := range p.Rules {
		if p.Rules[i].ID == r.ID {
			p.Rules[i] = r
			return nil
		}
	}
	p.Rules = append(p.Rules, r)
	return nil
}

// RemoveByID drops a rule, reporting whether it was there.
func (p *Policy) RemoveByID(id string) bool {
	for i, r := range p.Rules {
		if r.ID == id {
			p.Rules = slices.Delete(p.Rules, i, i+1)
			return true
		}
	}
	return false
}

// Encode renders the policy as TOML.
func (p *Policy) Encode() ([]byte, error) {
	var b strings.Builder
	b.WriteString("# swrm guard policy. Rules apply to every CLI unless targets says otherwise.\n")
	b.WriteString("# Precedence is deny > ask > allow; the first match within a tier wins.\n")
	b.WriteString("# `swrm policy test <command>` shows what a command would hit.\n\n")
	if err := toml.NewEncoder(&b).Encode(p); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// TraceStep is one rule the evaluator considered.
type TraceStep struct {
	RuleID   string
	Pattern  string // the pattern that matched, when one did
	Decision Decision
	Matched  bool
	Skipped  string // why it was not considered at all
}

// Trace is a full account of an evaluation.
type Trace struct {
	Verdict Verdict
	Steps   []TraceStep
	Note    string // what the CLI cannot enforce, when that changes the verdict
}

// ContractOf is the hook contract of the registered CLI id; an unknown id gets the exit-code one.
func ContractOf(reg adapter.Registry, id string) adapter.HooksContract {
	if a, ok := reg.ByID(id); ok {
		return a.ConfigTargets().Hooks.Contract
	}
	return adapter.HooksExitCode
}

// ExplainFor is Explain as cliID would really act on it: a CLI with no hook
// contract runs everything, and a permission-map CLI (OpenCode) is given only
// the glob rules PermissionEntries and AllowEntries write.
func (p *Policy) ExplainFor(cliID string, contract adapter.HooksContract, command string) Trace {
	switch contract {
	case adapter.HooksNone:
		return Trace{Verdict: Verdict{Decision: Allow}, Note: "not enforced: " + cliID + " has no guard hook, so it would run this"}
	case adapter.HooksPermissionMap:
		sent := &Policy{compiled: p.compiled}
		_, uncarried := p.PermissionEntries(cliID)
		for _, r := range p.Rules {
			if r.MatchType != "regex" && (r.Decision != Allow || len(uncarried) == 0) {
				sent.Rules = append(sent.Rules, r)
			}
		}
		tr, full := sent.Explain(cliID, command), p.Explain(cliID, command)
		if full.Verdict.Decision != tr.Verdict.Decision {
			tr.Note = "not enforced there: " + full.Verdict.RuleID + " is a regex, which " + cliID + "'s permission map cannot carry"
		}
		return tr
	}
	return p.Explain(cliID, command)
}

// Explain evaluates a command and records every rule considered and why.
//
// This exists because a policy rule is otherwise unverifiable: it is written by
// hand, materialized into four CLIs' hook configs, and only observed the next
// time a command happens to be run. Being able to ask "what would this do to
// this command" before saving is the difference between a guard and a guess.
//
// Evaluate stays byte-identical — it is the hook hot path — and a test asserts
// the two always agree on the verdict.
func (p *Policy) Explain(cliID, command string) Trace {
	var tr Trace
	cands := commandCandidates{command: command}
	for _, tier := range []Decision{Deny, Ask, Allow} {
		for _, r := range p.Rules {
			if r.Decision != tier {
				// Not skipped, just not this tier's turn yet; recorded only once
				// it is, so the trace reads in evaluation order.
				continue
			}
			if len(r.Targets) > 0 && !slices.Contains(r.Targets, cliID) {
				tr.Steps = append(tr.Steps, TraceStep{
					RuleID: r.ID, Decision: r.Decision,
					Skipped: "targets are " + strings.Join(r.Targets, ",") + ", not " + cliID,
				})
				continue
			}
			step := TraceStep{RuleID: r.ID, Decision: r.Decision}
			for _, pat := range r.Match {
				re, err := p.matcher(pat, r.MatchType)
				if err != nil {
					step.Skipped = "pattern " + pat + " does not compile"
					continue
				}
				if cands.match(re, tier != Allow, singleCommand(pat, r.MatchType)) {
					step.Matched, step.Pattern = true, pat
					break
				}
			}
			tr.Steps = append(tr.Steps, step)
			if step.Matched && tr.Verdict.RuleID == "" {
				tr.Verdict = Verdict{Decision: tier, RuleID: r.ID, Message: r.Message}
			}
		}
		if tr.Verdict.RuleID != "" {
			return tr
		}
	}
	tr.Verdict = Verdict{Decision: Allow}
	return tr
}

// Summary is a one-line account of a verdict, for a status bar or a form.
func (tr Trace) Summary() string {
	if tr.Verdict.RuleID == "" {
		return "allow · no rule matches"
	}
	s := string(tr.Verdict.Decision) + " · " + tr.Verdict.RuleID
	for _, st := range tr.Steps {
		if st.Matched && st.RuleID == tr.Verdict.RuleID {
			s += " (" + st.Pattern + ")"
			break
		}
	}
	if tr.Verdict.Message != "" {
		s += " — " + tr.Verdict.Message
	}
	if tr.Note != "" {
		s += " · " + tr.Note
	}
	return s
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package hooks defines guard policies once and evaluates them for every
// CLI's hook contract. The generated hook entries all invoke
// `swrm hook exec --cli <id>` — one Go implementation instead of N
// generated shell scripts, so extraction/matching can't drift per CLI.
package hooks

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type Decision string

const (
	Deny  Decision = "deny"
	Ask   Decision = "ask"
	Allow Decision = "allow"
)

type Rule struct {
	ID        string   `toml:"id"`
	Match     []string `toml:"match"`
	MatchType string   `toml:"match_type"` // "glob" (default) | "regex"
	Decision  Decision `toml:"decision"`
	Message   string   `toml:"message"`
	Targets   []string `toml:"targets"` // empty = all CLIs
}

type Policy struct {
	Rules []Rule `toml:"rule"`

	// compiled holds the matchers Parse built while validating, keyed by
	// matchKey, so a hook call compiles no pattern twice.
	compiled map[string]*regexp.Regexp
}

// Clone returns a deep copy of the policy. Used by the live preview in
// the policy form so the form's onChange can evaluate a draft against
// the canonical state without mutating what the screen actually holds.
func (p *Policy) Clone() *Policy {
	if p == nil {
		return nil
	}
	out := &Policy{Rules: make([]Rule, len(p.Rules)), compiled: p.compiled}
	copy(out.Rules, p.Rules)
	return out
}

func Load(path string) (*Policy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Policy{}, nil
		}
		return nil, err
	}
	p, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// Parse is the one reading of a policy file: what it refuses, the hook runtime
// denies every command for.
func Parse(data []byte) (*Policy, error) {
	var p Policy
	md, err := toml.Decode(string(data), &p)
	if err != nil {
		return nil, err
	}
	// A misspelled key loads as nothing: `[[rules]]` is an empty policy that
	// allows everything, `match_typ` turns a deny regex into a glob.
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown key %s", strings.Join(keys, ", "))
	}
	// Name unnamed rules before validating, so a hand-written policy that omits
	// ids still loads while everything else is held to one standard.
	for i, r := range p.Rules {
		if r.ID == "" {
			p.Rules[i].ID = fmt.Sprintf("rule-%d", i)
		}
	}
	// One validator for loading and for authoring: a rule swrm would refuse to
	// write must not be a rule it will happily read.
	if p.compiled, err = p.validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

type Verdict struct {
	Decision Decision
	RuleID   string
	Message  string
}

// Evaluate applies precedence deny > ask > allow; first match within a tier
// wins; no match = allow.
func (p *Policy) Evaluate(cliID, command string) Verdict {
	cands := commandCandidates{command: command}
	for _, tier := range []Decision{Deny, Ask, Allow} {
		for _, r := range p.Rules {
			if r.Decision != tier {
				continue
			}
			if len(r.Targets) > 0 && !slices.Contains(r.Targets, cliID) {
				continue
			}
			for _, pat := range r.Match {
				re, err := p.matcher(pat, r.MatchType)
				if err != nil {
					continue // validated at load; unreachable
				}
				if cands.match(re, tier != Allow, singleCommand(pat, r.MatchType)) {
					return Verdict{Decision: tier, RuleID: r.ID, Message: r.Message}
				}
			}
		}
	}
	return Verdict{Decision: Allow}
}

// matchKey names a pattern in Policy.compiled.
func matchKey(pattern, matchType string) string {
	if matchType == "regex" {
		return "regex\x00" + pattern
	}
	return "glob\x00" + pattern
}

// matcher is the pattern's compiled form: the one Parse kept, else compiled
// now (a rule added after Parse, or a policy built in code).
func (p *Policy) matcher(pattern, matchType string) (*regexp.Regexp, error) {
	if re, ok := p.compiled[matchKey(pattern, matchType)]; ok {
		return re, nil
	}
	return compile(pattern, matchType)
}

// compile turns a glob (shell-case semantics: whole-string, * crosses
// everything including spaces and slashes) or regex pattern into a
// whole-string matcher. A glob ending in " *" also matches the bare command
// (`flutter *` matches `flutter`), as OpenCode's does.
func compile(pattern, matchType string) (*regexp.Regexp, error) {
	if matchType == "regex" {
		return regexp.Compile("(?s)^(?:" + pattern + ")$")
	}
	var b strings.Builder
	b.WriteString("(?s)^")
	tail := ""
	if strings.HasSuffix(pattern, " *") {
		pattern, tail = strings.TrimSuffix(pattern, " *"), "( .*)?"
	}
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString(tail + "$")
	return regexp.Compile(b.String())
}

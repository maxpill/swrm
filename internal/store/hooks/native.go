// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/maxpill/swrm/internal/adapter"
)

// NativeEntry is one rule in a CLI's own permission format.
type NativeEntry struct {
	Text     string   // Bash(<glob>), command(<prefix>), or a Codex pattern's words
	Words    []string // the pattern of a Codex prefix_rule
	Decision Decision
	Message  string
}

// HookOnly is one pattern the CLI's own format cannot carry.
type HookOnly struct {
	RuleID  string
	Pattern string
	Why     string
}

// Native is the policy in one CLI's own permission format.
type Native struct {
	Entries  []NativeEntry
	HookOnly []HookOnly
	// Wider are exact patterns that a prefix format also applies to longer commands.
	Wider []string
}

const (
	WhyRegex      = "regex"
	whyEverything = "matches every command"
	whyCodexAllow = "an allow, which Codex would run outside its sandbox"
)

// Native translates cliID's rules; an entry two rules share takes the stricter decision.
func (p *Policy) Native(cliID string, format adapter.PermissionsFormat) Native {
	var n Native
	at := map[string]int{}
	exact := map[string]bool{}
	for _, tier := range []Decision{Deny, Ask, Allow} {
		for _, r := range p.Rules {
			if r.Decision != tier || len(r.Targets) > 0 && !slices.Contains(r.Targets, cliID) {
				continue
			}
			for _, pat := range r.Match {
				entries, why := NativePattern(format, r, pat)
				if why != "" {
					n.HookOnly = append(n.HookOnly, HookOnly{r.ID, pat, why})
				}
				for _, e := range entries {
					if _, dup := at[e.Text]; !dup {
						at[e.Text] = len(n.Entries)
						n.Entries = append(n.Entries, e)
					}
					if format != adapter.PermissionsClaude && n.Entries[at[e.Text]].Decision == tier {
						was, seen := exact[e.Text]
						exact[e.Text] = !strings.HasSuffix(pat, " *") && (was || !seen)
					}
				}
			}
		}
	}
	for _, e := range n.Entries {
		if exact[e.Text] {
			n.Wider = append(n.Wider, e.Text)
		}
	}
	return n
}

// NativePattern is one pattern of r in a CLI's own format, or why it has none.
func NativePattern(format adapter.PermissionsFormat, r Rule, pat string) (entries []NativeEntry, why string) {
	switch {
	case r.MatchType == "regex":
		return nil, WhyRegex
	case matchesEverything(pat):
		return nil, whyEverything
	}
	entry := NativeEntry{Decision: r.Decision, Message: r.Message}
	if entry.Message == "" {
		entry.Message = "swrm guard rule " + r.ID
	}
	if format == adapter.PermissionsClaude {
		if why := claudeReadsDifferently(pat, r.Decision); why != "" {
			return nil, why
		}
		globs := []string{pat}
		// Claude lets a trailing " *" match the bare command only as the sole wildcard.
		if bare, ok := strings.CutSuffix(pat, " *"); ok && strings.Contains(bare, "*") {
			globs = append(globs, bare)
		}
		for _, g := range globs {
			entry.Text = "Bash(" + g + ")"
			entries = append(entries, entry)
		}
		return entries, ""
	}

	words, prefix := plainWords(pat)
	if words == nil {
		return nil, "not plain words with a ` *` at most at the end"
	}
	switch format {
	case adapter.PermissionsCodex:
		if r.Decision == Allow {
			return nil, whyCodexAllow
		}
		if slices.Contains(shellNames, path.Base(words[0])) {
			return nil, "names the shell Codex runs every command in"
		}
		entry.Text, entry.Words = strings.Join(words, " "), words
	case adapter.PermissionsAgy:
		if r.Decision == Allow && !prefix {
			return nil, "an exact allow, which Antigravity would widen to a prefix"
		}
		if strings.HasPrefix(pat, "regex:") {
			return nil, "read as a regex there"
		}
		entry.Text = "command(" + strings.Join(words, " ") + ")"
	default:
		return nil, "no native format"
	}
	return []NativeEntry{entry}, ""
}

// AllowEntries are cliID's allow globs for a permission map, less any pattern a
// deny or ask rule also names. With a deny or ask the map cannot carry there are
// none: an allow could cover what that rule forbids.
func (p *Policy) AllowEntries(cliID string) (patterns, skipped []string) {
	strict, uncarried := p.PermissionEntries(cliID)
	taken := map[string]bool{}
	for _, e := range strict {
		taken[e.Pattern] = true
	}
	for _, r := range p.Rules {
		if r.Decision != Allow || len(r.Targets) > 0 && !slices.Contains(r.Targets, cliID) {
			continue
		}
		for _, m := range r.Match {
			switch {
			case len(uncarried) > 0 || r.MatchType == "regex" || matchesEverything(m):
				skipped = append(skipped, m)
			case !taken[m]:
				taken[m] = true
				patterns = append(patterns, m)
			}
		}
	}
	return patterns, skipped
}

// matchesEverything: as a deny, such a rule takes the shell away altogether.
func matchesEverything(pat string) bool { return strings.Trim(pat, "*? \t\n") == "" }

// claudeWrappers are stripped by Claude Code before it matches a Bash rule.
var claudeWrappers = []string{"timeout", "time", "nice", "nohup", "stdbuf", "command", "builtin", "noglob"}

// claudeReadsDifferently says why Bash(pat) would not mean in Claude Code what pat means here.
func claudeReadsDifferently(pat string, d Decision) string {
	first, _, _ := strings.Cut(pat, " ")
	bare, tail := strings.CutSuffix(pat, " *")
	star := strings.IndexByte(pat, '*')
	switch {
	case strings.TrimSpace(pat) != pat:
		return "has a space at one end"
	case strings.ContainsAny(pat, "?()\\"):
		return "has ?, a parenthesis or a backslash, which Claude reads its own way"
	case strings.ContainsAny(pat, ";&|<>`\n"):
		return "has a shell operator, where Claude splits a command before matching"
	case strings.HasSuffix(pat, ":*"):
		return "ends in :*, which Claude reads as ` *`"
	case isParameter(pat):
		return "starts with name:, which Claude reads as a tool parameter"
	case strings.Contains(first, "=") || slices.Contains(claudeWrappers, first):
		return "starts with an assignment or a wrapper, which Claude strips before matching"
	case tail && strings.HasSuffix(bare, " *"):
		return "ends in two wildcards, which Claude would also match without the first"
	case d == Allow && star >= 0 && star < len(pat)-1 && len(strings.Fields(pat[:star])) < 2:
		return "an allow with a wildcard before the subcommand, which would allow any of them"
	}
	return ""
}

func isParameter(pat string) bool {
	name, _, ok := strings.Cut(pat, ":")
	name = strings.TrimSpace(name)
	return ok && name != "" && strings.IndexFunc(name, func(r rune) bool {
		return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) < 0
}

const plainRunes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:=+@%, "

// plainWords splits a pattern into argv words when the shell would leave every one as it is.
func plainWords(pat string) (words []string, prefix bool) {
	bare, prefix := strings.CutSuffix(pat, " *")
	if strings.IndexFunc(bare, func(r rune) bool { return !strings.ContainsRune(plainRunes, r) }) >= 0 {
		return nil, false
	}
	words = strings.Fields(bare)
	if len(words) == 0 || strings.Contains(words[0], "=") {
		return nil, false
	}
	return words, prefix
}

// NativeSummary says whether the rule behind tr also stands in cliID's own
// permissions, or only in one of the two layers.
func (p *Policy) NativeSummary(cliID string, t adapter.ConfigTargets, tr Trace) string {
	rule, ok := p.ByID(tr.Verdict.RuleID)
	i := slices.IndexFunc(tr.Steps, func(s TraceStep) bool { return s.Matched && s.RuleID == rule.ID })
	if !ok || i < 0 {
		return ""
	}
	pat := tr.Steps[i].Pattern
	switch {
	case t.Hooks.Contract == adapter.HooksPermissionMap:
		return "native only: permission.bash " + strconv.Quote(pat) + " (" + cliID + " has no guard hook)"
	case t.Permissions.Path == "":
		return ""
	}
	entries, why := NativePattern(t.Permissions.Format, rule, pat)
	if why != "" {
		return "hook only: " + strconv.Quote(pat) + " has no native rule in " + cliID + " — " + why
	}
	return "hook, and native in " + cliID + ": " + entries[0].Text
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import "slices"

// PermEntry is one pattern of a permission map and the action it takes.
type PermEntry struct {
	Pattern string
	Action  Decision
}

// PermissionEntries is the policy as a last-match-wins permission map for
// cliID: its glob deny and ask patterns, asks first so a deny still wins
// where both match. Allow rules are left out — an allow placed after the
// user's own denies would lift them. skipped names the regex rules a glob
// map cannot express.
func (p *Policy) PermissionEntries(cliID string) (entries []PermEntry, skipped []string) {
	action := map[string]Decision{}
	var asks, denies []string
	for _, r := range p.Rules {
		if r.Decision == Allow || len(r.Targets) > 0 && !slices.Contains(r.Targets, cliID) {
			continue
		}
		if r.MatchType == "regex" {
			skipped = append(skipped, r.ID)
			continue
		}
		for _, m := range r.Match {
			switch prev, seen := action[m]; {
			case !seen && r.Decision == Deny:
				denies = append(denies, m)
			case !seen:
				asks = append(asks, m)
			case prev == Ask && r.Decision == Deny:
				asks = slices.DeleteFunc(asks, func(s string) bool { return s == m })
				denies = append(denies, m)
			default:
				continue
			}
			action[m] = r.Decision
		}
	}
	for _, m := range asks {
		entries = append(entries, PermEntry{m, Ask})
	}
	for _, m := range denies {
		entries = append(entries, PermEntry{m, Deny})
	}
	return entries, skipped
}

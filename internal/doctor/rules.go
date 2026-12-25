// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

// rulesCheck reports on one CLI's rules file. The primary is the source of
// the canonical rules rather than a target, and other CLIs commonly symlink
// their instructions file straight to it (~/.codex/AGENTS.md →
// ~/.claude/CLAUDE.md), so neither is ever written to and neither can drift.
func rulesCheck(l store.Layout, lock *store.Lock, cliID string, t adapter.ConfigTargets, primary, primaryRules string) Check {
	return rulesCheckWithMode(l, lock, cliID, t, primary, primaryRules, false)
}

func rulesCheckWithMode(l store.Layout, lock *store.Lock, cliID string, t adapter.ConfigTargets, primary, primaryRules string, profile bool) Check {
	switch {
	case primary == "":
		return Check{CLI: cliID, Name: "rules", Status: Skip, Detail: "no valid rules primary — see the rules primary check"}
	case cliID == primary && !profile:
		data, err := os.ReadFile(t.RulesFile)
		remedy := `; name the CLI whose rules file you keep with [rules] primary = "<cli>" in ` + l.ManifestPath()
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return Check{CLI: cliID, Name: "rules", Status: Warn,
				Detail: "primary " + t.RulesFile + " is missing — " + cliID + " has no rules and sync has nothing to pull" + remedy}
		case err != nil:
			return Check{CLI: cliID, Name: "rules", Status: Warn, Detail: err.Error()}
		case strings.TrimSpace(string(data)) == "":
			return Check{CLI: cliID, Name: "rules", Status: Warn,
				Detail: "primary " + t.RulesFile + " is empty — " + cliID + " has no rules and sync has nothing to pull" + remedy}
		}
		return Check{CLI: cliID, Name: "rules", Status: OK,
			Detail: "primary — source of the canonical rules"}
	case store.SameFile(t.RulesFile, primaryRules):
		return Check{CLI: cliID, Name: "rules", Status: OK,
			Detail: "same file as " + primary + "'s (symlink)"}
	}
	current, desired, applicable := rulesPayload(l, t)
	return driftCheck(lock, cliID, "rules", t.RulesFile, current, desired, applicable)
}

// rulesPayload recomputes what the CLI's rules target currently carries in
// the managed region.
func rulesPayload(l store.Layout, t adapter.ConfigTargets) (current, desired string, applicable bool) {
	if t.RulesFile == "" {
		return "", "", false
	}
	canonical, err := l.CanonicalRules()
	if err != nil || canonical == "" {
		return "", "", false
	}
	switch t.RulesStrategy {
	case adapter.ManagedBlock:
		// Compared newline-trimmed, as sync stores it, so a trailing newline alone is not drift.
		desired := strings.Trim(canonical, "\n")
		data, err := os.ReadFile(t.RulesFile)
		if err != nil {
			return "", desired, true
		}
		current, _ := store.ExtractBlock(string(data), store.MarkdownMarkers)
		return current, desired, true
	}
	return "", "", false
}

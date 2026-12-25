// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aymanbagabas/go-udiff"

	"github.com/maxpill/swrm/internal/adapter"
)

// CanonicalRules reads the store's global rules body ("" when absent).
func (l Layout) CanonicalRules() (string, error) {
	data, err := os.ReadFile(l.RulesFile())
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

// PullRules makes the primary CLI's instructions file the canonical rules.
// This is the only direction prose ever travels backwards, and it comes from
// exactly one file: merging five hand-written documents into one has no
// correct answer, and getting it wrong damages text nobody can regenerate.
//
// Any managed block is stripped first. Without that, pushing the result back
// out would nest a copy of the rules inside the rules, once per sync.
func (l Layout) PullRules(primaryRulesFile string, dryRun bool) (changed bool, diff string, err error) {
	_, changed, diff, err = l.pullRules(primaryRulesFile, dryRun)
	return changed, diff, err
}

// pullRules also returns the rules the store holds afterwards, so a dry-run
// can materialize what a real run would pull instead of the stale copy.
func (l Layout) pullRules(primaryRulesFile string, dryRun bool) (rules string, changed bool, diff string, err error) {
	current, err := l.CanonicalRules()
	if err != nil {
		return "", false, "", err
	}
	if primaryRulesFile == "" {
		return current, false, "", nil
	}
	data, err := os.ReadFile(primaryRulesFile)
	if err != nil {
		if os.IsNotExist(err) {
			return current, false, "", nil
		}
		return "", false, "", err
	}
	if BrokenBlock(string(data), MarkdownMarkers) {
		return "", false, "", fmt.Errorf("corrupt managed markers in %s; fix or remove them by hand", primaryRulesFile)
	}
	body := strings.TrimSpace(stripBlock(string(data), MarkdownMarkers))
	if body == "" || strings.TrimSpace(current) == body {
		return current, false, "", nil
	}
	if dryRun {
		return body + "\n", true, dryRunDiff(l.RulesFile(), current, body+"\n"), nil
	}
	if err := os.MkdirAll(filepath.Dir(l.RulesFile()), 0o755); err != nil {
		return "", false, "", err
	}
	if _, err := os.Stat(l.RulesFile()); err == nil {
		if _, err := backup(l.BackupsDir(), l.RulesFile()); err != nil {
			return "", false, "", err
		}
	}
	return body + "\n", true, "", writeFileAtomic(l.RulesFile(), []byte(body+"\n"), 0o644)
}

// dryRunDiff renders the unified diff a dry-run would apply. Only ever
// computed on dry-run — a real sync doesn't pay for it.
func dryRunDiff(path, before, after string) string {
	return udiff.Unified(path, path+" (after sync)", before, after)
}

// SyncRules materializes the canonical rules into one CLI's instructions
// file. ManagedBlock inlines the body between markers (first touch backs the
// file up). Returns the materialized payload for lock recording ("" = skipped).
func (l Layout) SyncRules(cliID string, t adapter.ConfigTargets, dryRun bool) (payload string, changed bool, diff string, err error) {
	if t.RulesFile == "" {
		return "", false, "", nil
	}
	canonical, err := l.CanonicalRules()
	if err != nil {
		return "", false, "", err
	}
	return l.syncRules(t, canonical, dryRun)
}

func (l Layout) syncRules(t adapter.ConfigTargets, canonical string, dryRun bool) (payload string, changed bool, diff string, err error) {
	if t.RulesFile == "" {
		return "", false, "", nil
	}
	if canonical == "" {
		return "", false, "", nil // nothing canonical yet — don't create empty blocks
	}

	switch t.RulesStrategy {
	case adapter.ManagedBlock:
		return l.syncRulesManagedBlock(t.RulesFile, canonical, dryRun)
	default:
		return "", false, "", fmt.Errorf("unknown rules strategy %d", t.RulesStrategy)
	}
}

// syncRulesManagedBlock starts over once when the CLI writes the file meanwhile
// (Claude's `#` memory shortcut), then leaves it for the next sync.
func (l Layout) syncRulesManagedBlock(path, canonical string, dryRun bool) (payload string, changed bool, diff string, err error) {
	err = retryVendor(func() error {
		payload, changed, diff, err = l.syncRulesManagedBlockOnce(path, canonical, dryRun)
		return err
	})
	return payload, changed, diff, err
}

func (l Layout) syncRulesManagedBlockOnce(path, canonical string, dryRun bool) (string, bool, string, error) {
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !os.IsNotExist(err) {
		return "", false, "", err
	}
	desired := strings.Trim(canonical, "\n")
	updated, changed, err := UpsertBlock(existing, canonical, MarkdownMarkers)
	if err != nil {
		return "", false, "", err
	}
	if !changed {
		return desired, false, "", nil
	}
	if dryRun {
		return desired, true, dryRunDiff(path, existing, updated), nil
	}
	if existing != "" {
		if _, ok := ExtractBlock(existing, MarkdownMarkers); !ok {
			// First touch of a hand-written file — snapshot it.
			if _, err := backup(l.BackupsDir(), path); err != nil {
				return "", false, "", err
			}
		}
	}
	return desired, true, "", writeVendorFile(path, existing, []byte(updated), 0o644)
}

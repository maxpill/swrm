// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
)

type ImportResult struct {
	Skill  string
	From   string
	Action string // "imported", "exists", "error"
	Err    error
}

// ImportSkills copies skills found in a CLI's skills dir into the store.
// Symlinked entries are resolved and their content copied — the store
// becomes the canonical copy. Originals are never modified; a later sync
// (with the original manually removed or via --adopt flows) takes over.
// Name collisions keep the store's existing version.
func (l Layout) ImportSkills(fromDir string) ([]ImportResult, error) {
	entries, err := os.ReadDir(fromDir)
	if err != nil {
		return nil, err
	}
	var results []ImportResult
	for _, e := range entries {
		src := filepath.Join(fromDir, e.Name())
		resolved, err := filepath.EvalSymlinks(src)
		if err != nil {
			results = append(results, ImportResult{Skill: e.Name(), From: src, Action: "error", Err: err})
			continue
		}
		st, err := os.Stat(resolved)
		if err != nil || !st.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(resolved, "SKILL.md")); err != nil {
			continue // not a skill
		}
		// Skip entries that already resolve into the store (previously synced).
		if owned, _ := l.ownsLink(src); owned {
			results = append(results, ImportResult{Skill: e.Name(), From: src, Action: "exists"})
			continue
		}
		if !ValidSkillName(e.Name()) {
			results = append(results, ImportResult{Skill: e.Name(), From: src, Action: "error",
				Err: fmt.Errorf("not a valid skill name (lowercase letters, digits and hyphens)")})
			continue
		}
		dst := filepath.Join(l.SkillsDir(), e.Name())
		if _, err := os.Stat(dst); err == nil {
			results = append(results, ImportResult{Skill: e.Name(), From: src, Action: "exists"})
			continue
		}
		if err := os.MkdirAll(l.SkillsDir(), 0o755); err != nil {
			return results, err
		}
		if err := l.copySkillAtomic(resolved, dst); err != nil {
			results = append(results, ImportResult{Skill: e.Name(), From: src, Action: "error",
				Err: fmt.Errorf("copy: %w", err)})
			continue
		}
		results = append(results, ImportResult{Skill: e.Name(), From: src, Action: "imported"})
	}
	return results, nil
}

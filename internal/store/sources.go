// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
)

// SourceProblem is a store source that is gone while the lock says swrm
// materialized from it: the user's files, or a mount, are unknown, not empty.
type SourceProblem struct {
	Kind string // hooks | mcp | skills | commands | agents | models
	Path string
	Why  string
}

func (p SourceProblem) Error() string {
	return fmt.Sprintf("store %s source %s %s — nothing is removed from any CLI for it; restore it or run `swrm sync` after recreating it empty on purpose", p.Kind, p.Path, p.Why)
}

// holds reports whether the lock records something swrm wrote for kind.
func (lk *Lock) holds(kind string) bool {
	for _, e := range lk.Entries {
		if e.Kind != kind {
			continue
		}
		if kind != "mcp" {
			if e.Hash != "" || len(e.Items) > 0 {
				return true
			}
			continue
		}
		// servers.toml may never have existed: only a server written from it counts.
		for _, it := range e.Items {
			if it.Def != nil {
				return true
			}
		}
	}
	return false
}

// missingWhy is "" when path exists (through links), else what is wrong.
func missingWhy(path string, dir bool) string {
	st, err := os.Stat(path)
	if err == nil {
		if dir && !st.IsDir() {
			return "is not a directory"
		}
		return ""
	}
	if _, lerr := os.Lstat(path); lerr == nil {
		return "is a link to a missing path"
	}
	if os.IsNotExist(err) {
		return "is missing"
	}
	return "cannot be read: " + err.Error()
}

// SourceProblems lists every store source that is missing or dangling while
// the lock holds entries of its kind. A fresh install (no entries) has none,
// and an existing empty source still means "none". The plugins dir is not one:
// every sync rebuilds it from the plugin CLI's own list.
func (l Layout) SourceProblems(lock *Lock) []SourceProblem {
	var out []SourceProblem
	check := func(kind, path string, dir bool) {
		if !lock.holds(kind) && (kind != "hooks" || !lock.holds(permissionsKind)) {
			return
		}
		if why := missingWhy(path, dir); why != "" {
			out = append(out, SourceProblem{Kind: kind, Path: path, Why: why})
		}
	}
	check("hooks", l.HookPolicyPath(), false)
	check("mcp", l.MCPFile(), false)
	check("skills", l.SkillsDir(), true)
	check("commands", l.CommandsDir(), true)
	check("agents", l.AgentsDir(), true)
	check("models", l.ModelsFile(), false)
	return out
}

// sourceGone refuses to write one item where its kind's source is missing: the
// next sync would read every other item as deleted.
func (l Layout) sourceGone(kind string) error {
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		return err
	}
	for _, p := range l.SourceProblems(lock) {
		if p.Kind == kind {
			return p
		}
	}
	return nil
}

// held is the set of kinds a pass must leave alone.
type held map[string]bool

func heldKinds(ps []SourceProblem) held {
	h := held{}
	for _, p := range ps {
		h[p.Kind] = true
	}
	return h
}

// initDirs creates the store skeleton except where a held source sits: an
// empty directory made there would turn "unknown" into "no items".
func (l Layout) initDirs(h held) error {
	dirs := []struct {
		kind, dir string
	}{
		{"skills", l.SkillsDir()},
		{"commands", l.CommandsDir()},
		{"agents", l.AgentsDir()},
		{"", filepath.Dir(l.RulesFile())},
		{"mcp", filepath.Dir(l.MCPFile())},
		{"", l.MemoryDir()},
		{"hooks", filepath.Dir(l.HookPolicyPath())},
		{"", l.StateDir()},
		{"", l.BackupsDir()},
	}
	for _, d := range dirs {
		if d.kind != "" && h[d.kind] {
			continue
		}
		// A symlinked entry (memory → another tree) is the user's; a dangling one must not stop Init.
		if st, err := os.Lstat(d.dir); err == nil && st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := os.MkdirAll(d.dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

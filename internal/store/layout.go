// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package store is swrm's canonical config store and its sync engine:
// skills, rules, MCP definitions, memory and hook policies live here once
// and are materialized into every CLI's native format.
package store

import (
	"path/filepath"

	"github.com/maxpill/swrm/internal/config"
)

type Layout struct {
	Root string
}

func Default() Layout { return Layout{Root: filepath.Join(config.Home(), "store")} }

func (l Layout) ManifestPath() string   { return filepath.Join(l.Root, "manifest.toml") }
func (l Layout) SkillsDir() string      { return filepath.Join(l.Root, "skills") }
func (l Layout) RulesFile() string      { return filepath.Join(l.Root, "rules", "global.md") }
func (l Layout) MCPFile() string        { return filepath.Join(l.Root, "mcp", "servers.toml") }
func (l Layout) MemoryDir() string      { return filepath.Join(l.Root, "memory") }
func (l Layout) HookPolicyPath() string { return filepath.Join(l.Root, "hooks", "policy.toml") }
func (l Layout) CommandsDir() string    { return filepath.Join(l.Root, "commands") }
func (l Layout) AgentsDir() string      { return filepath.Join(l.Root, "agents") }
func (l Layout) ModelsFile() string     { return filepath.Join(l.Root, "models.toml") }

// PluginsDir holds one link per enabled plugin of a plugin-source CLI, to its
// current install directory. Everything swrm materializes from a plugin points
// through it, so a plugin update moves one link instead of every CLI's.
func (l Layout) PluginsDir() string { return filepath.Join(l.Root, "plugins") }

func (l Layout) StateDir() string   { return filepath.Join(filepath.Dir(l.Root), "state") }
func (l Layout) LockPath() string   { return filepath.Join(l.StateDir(), "materialize.lock.json") }
func (l Layout) BackupsDir() string { return filepath.Join(l.StateDir(), "backups") }

// RenderDir holds the per-CLI conversions of store items a CLI cannot read
// as they are (a command as a skill). Derived: rewritten on every sync.
func (l Layout) RenderDir() string { return filepath.Join(l.StateDir(), "render") }

// Init creates the store skeleton (idempotent), except where a source the lock
// still holds entries of is gone: see SourceProblems.
func (l Layout) Init() error {
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		return err
	}
	return l.initDirs(heldKinds(l.SourceProblems(lock)))
}

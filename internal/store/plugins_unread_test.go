// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// flakyHome is a claude-like CLI whose profile home reads its own plugin list.
type flakyHome struct {
	pluginSyncAdapter
	home string
	fail *bool
}

func (h flakyHome) Plugins() ([]adapter.Plugin, error) {
	if h.home != "" && *h.fail {
		return nil, errors.New("settings.json unreadable")
	}
	if h.home != "" {
		return nil, nil
	}
	return h.plugins, nil
}

func (h flakyHome) ForHome(home string) adapter.Adapter {
	h.home = home
	h.targets = adapter.ConfigTargets{
		RulesFile: filepath.Join(home, "CLAUDE.md"),
		SkillsDir: filepath.Join(home, "skills"),
		MCP:       adapter.MCPConfigSpec{Path: filepath.Join(home, ".claude.json"), Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"},
		Commands:  adapter.CommandsSpec{Dir: filepath.Join(home, "commands"), Format: adapter.CommandsClaudeMD},
		Agents:    adapter.AgentsSpec{Dir: filepath.Join(home, "agents"), Format: adapter.AgentsClaudeMD},
		Hooks: adapter.HooksSpec{ConfigPath: filepath.Join(home, "settings.json"), Contract: adapter.HooksExitCode,
			Binding: adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse"}, PluginEvents: []string{"SessionStart"}},
	}
	return h
}

func TestUnreadablePluginListOfAProfileKeepsItsPluginItems(t *testing.T) {
	f := newItemsFixture(t)
	fail := false
	def := flakyHome{pluginSyncAdapter: pluginSyncAdapter{plugins: []adapter.Plugin{{Name: "kit", Root: f.plugin}}}, fail: &fail}
	def.id, def.installed = "claude", true
	def.targets = adapter.ConfigTargets{RulesFile: filepath.Join(f.claude, "CLAUDE.md"), SkillsDir: filepath.Join(f.claude, "skills")}
	reg := adapter.MustNewRegistry(def)
	work := filepath.Join(f.root, "work")
	opts := SyncOptions{Homes: func() ([]ProfileHome, error) { return []ProfileHome{{CLI: "claude", Name: "work", Home: work}}, nil }}
	f.reg = reg
	f.sync(opts)
	files := []string{"skills/pskill/SKILL.md", "commands/pcmd.md", "agents/pagent.md"}
	check := func(when string) {
		t.Helper()
		for _, p := range files {
			if !exists(filepath.Join(work, p)) {
				t.Errorf("%s: %s is gone", when, p)
			}
		}
		if !strings.Contains(read(t, filepath.Join(work, ".claude.json")), "pmcp") {
			t.Errorf("%s: plugin server is gone", when)
		}
		if !strings.Contains(read(t, filepath.Join(work, "settings.json")), "CLAUDE_PLUGIN_ROOT") {
			t.Errorf("%s: plugin hook is gone", when)
		}
	}
	check("setup")
	fail = true
	dryOpts := opts
	dryOpts.DryRun = true
	if rep := f.sync(dryOpts); rep.Changed() {
		t.Errorf("dry run: %q", rep.Lines)
	}
	if rep := f.sync(opts); rep.Changed() || !hasNote(rep, "claude@work", "not read") {
		t.Errorf("lines %q\nnotes %q", rep.Lines, rep.Notes)
	}
	check("unreadable")
	fail = false
	if rep := f.sync(opts); rep.Changed() {
		t.Errorf("after recovery: %q", rep.Lines)
	}
	check("recovered")
}

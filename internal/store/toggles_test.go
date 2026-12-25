// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestStaleToggleDoesNotRemoveTheCLIsOwnCopy(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	setDisabled(t, f.l, func(m *Manifest) {
		m.Commands.Disabled = []string{"claude:fresh"}
		m.Agents.Disabled = []string{"claude:reader"}
		m.Skills.Disabled = []string{"claude:tool"}
	})
	own := map[string]string{
		filepath.Join(f.claude, "commands", "fresh.md"):       "Fresh\n",
		filepath.Join(f.claude, "agents", "reader.md"):        readerAgent,
		filepath.Join(f.claude, "skills", "tool", "SKILL.md"): "---\nname: tool\ndescription: t\n---\nT\n",
	}
	for p, body := range own {
		writeFile(t, p, body)
	}
	f.dryThenReal()
	for p, body := range own {
		if !exists(p) || read(t, p) != body {
			t.Errorf("%s was removed or changed", p)
		}
	}
	for _, p := range []string{filepath.Join(f.oc, "commands", "fresh.md"), filepath.Join(f.oc, "agents", "reader.md"), filepath.Join(f.oc, "skills", "tool", "SKILL.md")} {
		if !exists(p) {
			t.Errorf("%s: not shared", p)
		}
	}
}

func TestRenamedServerSurvivesAStaleToggle(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}, "y": {Command: "go"}})
	setDisabled(t, w.l, func(m *Manifest) { m.MCP.Disabled = []string{"claude:z"} })
	w.editClaude(func(s map[string]any) { s["z"] = s["x"]; delete(s, "x") })
	w.dryThenReal()
	if got := claudeNames(w); !slices.Contains(got, "z") {
		t.Errorf("claude lost the server it renamed: %v", got)
	}
}

func TestRemovingAnItemClearsItsToggles(t *testing.T) {
	f := newItemsFixture(t)
	addSkill(t, f.l, "tool")
	addSkill(t, f.l, "pskill")
	writeFile(t, f.l.AgentPath("reader"), readerAgent)
	if err := (&MCPDefs{Servers: map[string]MCPDef{"srv": {Command: "run"}, "keep": {Command: "k"}}}).Save(f.l); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	setDisabled(t, f.l, func(m *Manifest) {
		m.Skills.Disabled = []string{"tool", "codex:tool", "codex:pskill", "other"}
		m.Commands.Disabled = []string{"codex:mine"}
		m.Agents.Disabled = []string{"codex:reader"}
		m.MCP.Disabled = []string{"opencode:srv", "keep"}
	})
	for _, name := range []string{"tool", "pskill"} {
		if _, err := f.l.RemoveSkill(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.l.RemoveCommand("mine"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.l.RemoveAgent("reader"); err != nil {
		t.Fatal(err)
	}
	if err := f.l.EditMCPDefs(context.Background(), func(d *MCPDefs) error { d.Remove("srv"); return nil }); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(f.l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	// pskill is a plugin's too: its toggle still means something.
	if !slices.Equal(m.Skills.Disabled, []string{"codex:pskill", "other"}) || len(m.Commands.Disabled) != 0 ||
		len(m.Agents.Disabled) != 0 || !slices.Equal(m.MCP.Disabled, []string{"keep"}) {
		t.Errorf("toggles left: %+v", m)
	}
}

func TestDeletingAServerInACLIClearsItsToggles(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}, "y": {Command: "go"}})
	setDisabled(t, w.l, func(m *Manifest) { m.MCP.Disabled = []string{"codex:x"} })
	w.sync(SyncOptions{})
	w.editClaude(func(s map[string]any) { delete(s, "x") })
	w.sync(SyncOptions{})
	if _, ok := w.store()["x"]; ok {
		t.Fatal("setup: x not deleted")
	}
	if m, _ := LoadManifest(w.l.ManifestPath()); len(m.MCP.Disabled) != 0 {
		t.Errorf("toggle left: %v", m.MCP.Disabled)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A deletion made in one CLI while another holds its own copy of the item
// does not reach the store: the copy would be adopted again next sync.
func TestDeletionKeptWhileAnotherCLIHoldsItsOwnCopy(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.AgentPath("rev"), "---\nname: rev\ndescription: r\n---\nstore\n")
	writeFile(t, f.l.CommandPath("cmd1"), "---\ndescription: c\n---\nstore\n")
	writeFile(t, f.l.SkillPath("sk"), "---\nname: sk\ndescription: s\n---\nstore\n")
	writeFile(t, f.l.AgentPath("rev2"), "---\nname: rev2\ndescription: r\n---\nstore\n")
	writeFile(t, f.l.CommandPath("cmd2"), "---\ndescription: c\n---\nstore\n")
	writeFile(t, f.l.SkillPath("sk2"), "---\nname: sk2\ndescription: s\n---\nstore\n")
	// OpenCode's own versions, with settings the store cannot carry.
	writeFile(t, filepath.Join(f.oc, "agents", "rev.md"), "---\ndescription: r\nmodel: x/y\npermission:\n  edit: deny\n---\nmine\n")
	writeFile(t, filepath.Join(f.oc, "commands", "cmd1.md"), "---\ndescription: c\nagent: build\n---\nmine\n")
	writeFile(t, filepath.Join(f.oc, "skills", "sk", "SKILL.md"), "---\nname: sk\ndescription: mine\n---\nmine\n")
	f.sync(SyncOptions{})

	for _, p := range []string{
		filepath.Join(f.claude, "agents", "rev.md"),
		filepath.Join(f.claude, "commands", "cmd1.md"),
		filepath.Join(f.claude, "skills", "sk"),
	} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	var notes string
	for range 2 {
		rep := f.sync(SyncOptions{})
		notes += strings.Join(rep.Notes, "\n")
	}
	for _, p := range []string{f.l.AgentPath("rev"), f.l.CommandPath("cmd1"), f.l.SkillPath("sk")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed from the store: %v", p, err)
		}
	}
	if !strings.Contains(notes, "opencode") || !strings.Contains(notes, "still holds its own copy") {
		t.Errorf("no note naming the holder:\n%s", notes)
	}
	if got := read(t, filepath.Join(f.oc, "agents", "rev.md")); !strings.Contains(got, "mine") {
		t.Errorf("opencode's own copy was touched:\n%s", got)
	}
}

// Only a copy the next sync would adopt again holds a deletion.
func TestHoldersIgnoresACopyAdoptionSkips(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.MCPFile(), "[servers.on]\ncommand = \"x\"\n[servers.off]\ncommand = \"x\"\n")
	var installed []adapter.Installed
	for _, a := range f.reg.All() {
		installed = append(installed, adapter.Installed{Adapter: a})
		if spec := a.ConfigTargets().MCP; a.Info().ID == "opencode" {
			writeFile(t, spec.Path, `{"mcp":{"on":{"type":"local","command":["mine"]},"off":{"type":"local","command":["mine"],"enabled":false}}}`)
		}
	}
	if got := f.l.Holders("mcp", "on", installed); !slices.Equal(got, []string{"opencode"}) {
		t.Errorf("holders of on = %v", got)
	}
	if got := f.l.Holders("mcp", "off", installed); len(got) != 0 {
		t.Errorf("a switched-off copy holds the deletion: %v", got)
	}
}

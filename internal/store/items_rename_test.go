// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestRenamedAndEditedCommandReachesEveryCLI(t *testing.T) {
	f := twoCommands(t)
	rename(t, filepath.Join(f.oc, "commands", "mine.md"), filepath.Join(f.oc, "commands", "renamed.md"), "Do mine", "Do it better")
	f.dryThenReal()
	if got := read(t, f.l.CommandPath("renamed")); !strings.Contains(got, "Do it better") || isManaged(got) {
		t.Errorf("store = %q", got)
	}
	if got := read(t, filepath.Join(f.claude, "commands", "renamed.md")); !strings.Contains(got, "Do it better") {
		t.Errorf("claude = %q", got)
	}
	for _, p := range []string{f.l.CommandPath("mine"), filepath.Join(f.claude, "commands", "mine.md"), filepath.Join(f.oc, "commands", "mine.md")} {
		if exists(p) {
			t.Errorf("%s survived the rename", p)
		}
	}
}

// The only command renamed is a rename, not a reset.
func TestRenamingTheOnlyCommandIsARename(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	rename(t, filepath.Join(f.oc, "commands", "mine.md"), filepath.Join(f.oc, "commands", "renamed.md"), "Do mine", "Do mine")
	f.dryThenReal()
	if exists(f.l.CommandPath("mine")) || !strings.Contains(read(t, f.l.CommandPath("renamed")), "allowed-tools: Bash") {
		t.Error("an unedited rename must move the store's item with the keys OpenCode does not show")
	}
}

func TestRenamedAgentKeepsWhatTheCLIDoesNotShow(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"codex", "codex/agents/reader.toml", "codex/agents/scout.toml"},
		{"opencode", "opencode/agents/reader.md", "opencode/agents/scout.md"},
		{"agy", "agy/agents/reader/agent.md", "agy/agents/scout/agent.md"},
		{"claude", "claude/agents/reader.md", "claude/agents/scout.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newItemsFixture(t)
			writeFile(t, f.l.AgentPath("reader"), readerAgent)
			f.sync(SyncOptions{})
			rename(t, filepath.Join(f.root, tc.from), filepath.Join(f.root, tc.to), "Read it.", "Read it.")
			f.dryThenReal()
			if exists(f.l.AgentPath("reader")) {
				t.Error("old name survived")
			}
			if got, want := read(t, f.l.AgentPath("scout")), strings.Replace(readerAgent, "name: reader", "name: scout", 1); got != want {
				t.Errorf("store = %q, want %q", got, want)
			}
			if got := read(t, filepath.Join(f.codex, "agents", "scout.toml")); !strings.Contains(got, `name = "scout"`) || !strings.HasPrefix(got, tomlMarker) {
				t.Errorf("codex = %q", got)
			}
		})
	}
}

func TestRenamedAndEditedAgentNamesTheSettingsItLoses(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.AgentPath("reader"), readerAgent)
	f.sync(SyncOptions{})
	rename(t, filepath.Join(f.codex, "agents", "reader.toml"), filepath.Join(f.codex, "agents", "scout.toml"), "Read it.", "Scout it.")
	rep := f.dryThenReal()
	if !strings.Contains(read(t, filepath.Join(f.claude, "agents", "scout.md")), "Scout it.") {
		t.Error("edited rename did not reach claude")
	}
	if !hasNote(rep, "scout", "without tools") {
		t.Errorf("lost tools not named:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

// A renamed file with settings the store cannot hold stays the user's.
func TestRenamedAgentWithItsOwnSettingsStaysAsWritten(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.AgentPath("reader"), readerAgent)
	f.sync(SyncOptions{})
	to := filepath.Join(f.codex, "agents", "scout.toml")
	rename(t, filepath.Join(f.codex, "agents", "reader.toml"), to, "developer_instructions", "model = \"gpt-x\"\ndeveloper_instructions")
	want := read(t, to)
	f.dryThenReal()
	if got := read(t, to); got != want {
		t.Errorf("codex file rewritten:\n%s", got)
	}
	if !exists(filepath.Join(f.claude, "agents", "scout.md")) {
		t.Error("scout not shared")
	}
}

func TestRenameToAnUnusableNameKeepsTheOriginal(t *testing.T) {
	f := twoCommands(t)
	to := filepath.Join(f.oc, "commands", "My Command.md")
	rename(t, filepath.Join(f.oc, "commands", "mine.md"), to, "Do mine", "Do more")
	rep := f.dryThenReal()
	if !exists(f.l.CommandPath("mine")) || !exists(filepath.Join(f.claude, "commands", "mine.md")) {
		t.Error("the original was deleted everywhere")
	}
	if !strings.Contains(read(t, to), "Do more") {
		t.Error("the user's file was touched")
	}
	if !hasNote(rep, "My Command", "not a valid name") || !hasNote(rep, "mine", "renamed to") {
		t.Errorf("notes:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

// swrm's own file for an item the store dropped while the CLI was not
// installed is not a new item, however often it syncs afterwards.
func TestLeftoverOfARemovedItemIsNotResurrected(t *testing.T) {
	f := twoCommands(t)
	full := f.reg
	var rest []adapter.Adapter
	for _, a := range full.All() {
		if a.Info().ID != "opencode" {
			rest = append(rest, a)
		}
	}
	f.reg = adapter.MustNewRegistry(rest...)
	if _, err := f.l.RemoveCommand("mine"); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	f.reg = full
	for range 3 {
		f.sync(SyncOptions{})
		if exists(f.l.CommandPath("mine")) || exists(filepath.Join(f.claude, "commands", "mine.md")) {
			t.Fatal("a removed command came back")
		}
	}
}

func TestCopyWithoutABaselineIsLeftAlone(t *testing.T) {
	f := twoCommands(t)
	cp := filepath.Join(f.oc, "commands", "mine-v2.md")
	writeFile(t, cp, read(t, filepath.Join(f.oc, "commands", "mine.md")))
	if err := os.Remove(f.l.LockPath()); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	if !exists(cp) || exists(f.l.CommandPath("mine-v2")) {
		t.Error("a copy was judged without a baseline")
	}
}

// A renamed agy agent directory that holds other files is never removed.
func TestRenamedAgentDirWithOtherFilesStays(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.AgentPath("reader"), readerAgent)
	f.sync(SyncOptions{})
	dir := filepath.Join(f.ag, "agents", "scout")
	rename(t, filepath.Join(f.ag, "agents", "reader", "agent.md"), filepath.Join(dir, "agent.md"), "Read it.", "Read it.")
	writeFile(t, filepath.Join(dir, "notes.txt"), "mine")
	f.dryThenReal()
	if !exists(filepath.Join(dir, "notes.txt")) || !exists(filepath.Join(dir, "agent.md")) {
		t.Error("the user's files were removed")
	}
	if !exists(f.l.AgentPath("scout")) {
		t.Error("scout not shared")
	}
}

// A copy of a plugin's agent keeps the restrictions its render left out.
func TestCopiedPluginAgentKeepsItsTools(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	writeFile(t, filepath.Join(f.oc, "agents", "mypagent.md"), read(t, filepath.Join(f.oc, "agents", "pagent.md")))
	f.dryThenReal()
	if got := read(t, f.l.AgentPath("mypagent")); !strings.Contains(got, "tools: Read") || !strings.Contains(got, "name: mypagent") {
		t.Errorf("store = %q", got)
	}
	if !exists(filepath.Join(f.oc, "agents", "pagent.md")) {
		t.Error("the plugin's own agent is gone")
	}
}

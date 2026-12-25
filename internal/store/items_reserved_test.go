// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (f *itemsFixture) reserve(names ...string) {
	f.reserved = names
	f.reg = f.registry(f.plugin)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A store agent named like an OpenCode built-in primary (plan) would become a subagent there.
// Reserving the name removes swrm's file from that CLI only.
func TestReservedAgentNameIsRemovedFromThatCLIOnly(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	ocPlan := filepath.Join(f.oc, "agents", "plan.md")
	if !exists(ocPlan) {
		t.Fatal("setup: opencode plan.md was not written")
	}

	f.reserve("build", "plan")
	dry := f.sync(SyncOptions{DryRun: true})
	rep := f.sync(SyncOptions{})
	norm := func(lines []string) []string { out := slices.Clone(lines); slices.Sort(out); return out }
	if got, want := norm(dry.Lines), norm(rep.Lines); !slices.Equal(got, want) {
		t.Errorf("dry run reported\n%s\nreal run did\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !hasLine(rep.Lines, "opencode", "plan", "removed") || hasLine(rep.Lines, "deleted in") {
		t.Errorf("want only swrm's own removal:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if exists(ocPlan) {
		t.Error("opencode plan.md survived")
	}
	for _, p := range []string{
		f.l.AgentPath("plan"),
		filepath.Join(f.claude, "agents", "plan.md"),
		filepath.Join(f.codex, "agents", "plan.toml"),
		filepath.Join(f.ag, "agents", "plan", "agent.md"),
	} {
		if !exists(p) {
			t.Errorf("%s is gone", p)
		}
	}

	again := f.sync(SyncOptions{})
	if len(again.Lines) != 0 {
		t.Errorf("second sync was not a no-op:\n%s", strings.Join(again.Lines, "\n"))
	}
	if !hasLine(again.Notes, "opencode", "plan", "not written") {
		t.Errorf("no standing note:\n%s", strings.Join(again.Notes, "\n"))
	}
}

// The baseline still lists plan when its file vanishes: that must not read as
// a deletion in OpenCode, while an ordinary agent's deletion still does.
func TestMissingReservedAgentIsNotPulledBack(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.AgentPath("other"), "---\nname: other\ndescription: Other\n---\nOther.\n")
	f.sync(SyncOptions{})
	if err := os.Remove(filepath.Join(f.oc, "agents", "plan.md")); err != nil {
		t.Fatal(err)
	}

	f.reserve("plan")
	rep := f.sync(SyncOptions{})
	if hasLine(rep.Lines, "plan", "deleted in") || !exists(f.l.AgentPath("plan")) || !exists(filepath.Join(f.claude, "agents", "plan.md")) {
		t.Fatalf("a reserved name was pulled back as a deletion:\n%s", strings.Join(rep.Lines, "\n"))
	}

	if err := os.Remove(filepath.Join(f.oc, "agents", "other.md")); err != nil {
		t.Fatal(err)
	}
	rep = f.sync(SyncOptions{})
	if !hasLine(rep.Lines, "other", "removed ← deleted in opencode") || exists(f.l.AgentPath("other")) {
		t.Errorf("an ordinary deletion was not pulled back:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestOwnFileWithReservedNameIsNeitherSharedNorTouched(t *testing.T) {
	f := newItemsFixture(t)
	f.reserve("build")
	own := filepath.Join(f.oc, "agents", "build.md")
	body := "---\ndescription: my build\nmode: primary\n---\nBuild it.\n"
	writeFile(t, own, body)

	rep := f.sync(SyncOptions{})
	if exists(f.l.AgentPath("build")) {
		t.Error("a reserved name was adopted into the store")
	}
	if read(t, own) != body {
		t.Error("the user's own build.md was touched")
	}
	if !hasLine(rep.Notes, "opencode", "build", "not shared") {
		t.Errorf("no skip note:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

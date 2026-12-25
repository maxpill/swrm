// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func normDry(lines []string) string {
	return strings.NewReplacer("would be ", "", "would adopt from", "adopted from").Replace(strings.Join(lines, "\n"))
}

// Adoption leaves a symlinked skill entry alone; the forward pass must not replace it with a store link,
// or edits to the user's copy stop reaching the CLI.
func TestAdoptedSymlinkedSkillStaysTheUsersLink(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{})
	own := writeSkillDir(t, t.TempDir(), "foo", "---\nname: foo\ndescription: d\n---\nmine\n")
	symlink(t, own, filepath.Join(w.skillA, "foo"))

	dry := w.sync(SyncOptions{DryRun: true})
	rep := w.sync(SyncOptions{})
	if got, _ := os.Readlink(filepath.Join(w.skillA, "foo")); got != own {
		t.Fatalf("claude's foo now points at %q, want the user's %q", got, own)
	}
	if !fileExists(w.l.SkillPath("foo")) {
		t.Fatal("foo was not adopted into the store")
	}
	if owned, _ := w.l.ownsLink(filepath.Join(w.skillB, "foo")); !owned {
		t.Error("codex did not get the adopted skill")
	}
	if normDry(dry.Lines) != stripBackups(rep.Lines) {
		t.Errorf("dry run and real run disagree:\ndry:  %s\nreal: %s", normDry(dry.Lines), stripBackups(rep.Lines))
	}
	if !hasLine(rep.Notes, "claude", "skipped-foreign") {
		t.Errorf("the kept link is not reported:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

// A dry run has no store copy yet, so it found nothing identical; the real run
// converts an identical real copy in another CLI and keeps the adopted entry.
func TestDryRunReportsSkillAdoptionLikeTheRealRun(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{})
	body := "---\nname: foo\ndescription: d\n---\nsame\n"
	writeSkillDir(t, w.skillA, "foo", body)
	writeSkillDir(t, w.skillB, "foo", body)

	dry := w.sync(SyncOptions{DryRun: true})
	rep := w.sync(SyncOptions{})
	if normDry(dry.Lines) != stripBackups(rep.Lines) {
		t.Errorf("dry run and real run disagree:\ndry:  %s\nreal: %s", normDry(dry.Lines), stripBackups(rep.Lines))
	}
	if hasLine(dry.Notes, "skipped-foreign") != hasLine(rep.Notes, "skipped-foreign") {
		t.Errorf("notes disagree:\ndry:  %q\nreal: %q", dry.Notes, rep.Notes)
	}
	for _, dir := range []string{w.skillA, w.skillB} {
		if owned, _ := w.l.ownsLink(filepath.Join(dir, "foo")); !owned {
			t.Errorf("%s/foo is not a store link after the real run", dir)
		}
	}
}

func TestSyncSkillsDryRunCreatesNothing(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "foo")
	dir := filepath.Join(t.TempDir(), "skills")
	m, _ := LoadManifest(l.ManifestPath())
	if _, err := l.SyncSkills("claude", dir, m, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dry-run created %s", dir)
	}
}

func TestRenamingASkillLinkIsNotADeletion(t *testing.T) {
	w := newTwoWay(t, nil, "alpha")
	if err := os.Rename(w.skillA+"/alpha", w.skillA+"/beta"); err != nil {
		t.Fatal(err)
	}
	rep := w.sync(SyncOptions{})
	if _, err := os.Stat(w.l.SkillDir("alpha")); err != nil {
		t.Fatalf("store skill deleted: %v", err)
	}
	if !hasNote(rep, "alpha", "beta") {
		t.Errorf("no note: %q", rep.Notes)
	}
}

func sharedSkillsDirs(t *testing.T, legacy bool) (Layout, adapter.Registry, string) {
	t.Helper()
	l := testLayout(t)
	addSkill(t, l, "alpha")
	addSkill(t, l, "beta")
	dir := t.TempDir()
	real, alias := filepath.Join(dir, "real"), filepath.Join(dir, "alias")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	codex := adapter.ConfigTargets{SkillsDir: alias}
	if legacy {
		codex = adapter.ConfigTargets{SkillsDir: filepath.Join(dir, "own"), LegacySkillsDirs: []string{alias}}
	}
	reg := syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{SkillsDir: real}},
		syncStub{id: "codex", t: codex},
	)
	return l, reg, real
}

func TestSharedSkillsDirWithPerCLIDisableKeepsTheStoreSkill(t *testing.T) {
	l, reg, real := sharedSkillsDirs(t, false)
	m := &Manifest{Version: 1}
	m.Skills.Disabled = []string{"codex:alpha"}
	if err := m.Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		if err != nil || len(rep.Errs) > 0 {
			t.Fatalf("sync %d: %v %v", i, err, rep.Errs)
		}
		if i > 0 && rep.Changed() {
			t.Fatalf("sync %d changed: %q", i, rep.Lines)
		}
	}
	if _, err := os.Stat(l.SkillDir("alpha")); err != nil {
		t.Fatalf("store skill deleted: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(real, "alpha")); err != nil {
		t.Fatalf("link removed though claude wants it: %v", err)
	}
}

func TestLegacySkillsDirThatAnotherCLIUsesIsNotUnlinked(t *testing.T) {
	l, reg, real := sharedSkillsDirs(t, true)
	for i := 0; i < 2; i++ {
		if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(filepath.Join(real, "alpha")); err != nil {
		t.Fatalf("link in a dir another CLI uses was unlinked: %v", err)
	}
	if _, err := os.Stat(l.SkillDir("alpha")); err != nil {
		t.Fatalf("store skill deleted: %v", err)
	}
}

func TestAdoptSavesServersWhenASkillCopyFailsAndLeavesNoPartialSkill(t *testing.T) {
	l := testLayout(t)
	src := filepath.Join(t.TempDir(), "broken")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: broken\n---\n"), 0o644)
	locked := filepath.Join(src, "zz-locked")
	if err := os.WriteFile(locked, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	items := []Adoptable{
		{Kind: "skill", CLI: "claude", Name: "broken", Path: src, entry: src},
		{Kind: "mcp", CLI: "claude", Name: "srv", def: MCPDef{Command: "run"}},
	}
	adopted, err := l.Adopt(items)
	if err == nil {
		t.Fatal("want the skill copy error")
	}
	if len(adopted) != 1 || adopted[0].Name != "srv" {
		t.Fatalf("adopted = %v, want only srv", adopted)
	}
	defs, _ := l.LoadMCPDefs()
	if _, ok := defs.Servers["srv"]; !ok {
		t.Fatal("server adoption was not saved")
	}
	if _, err := os.Stat(l.SkillDir("broken")); err == nil {
		t.Fatal("partial skill left in the store")
	}
}

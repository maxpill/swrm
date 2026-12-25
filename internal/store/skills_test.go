// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testLayout(t *testing.T) Layout {
	t.Helper()
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	return l
}

func addSkill(t *testing.T, l Layout, name string) {
	t.Helper()
	dir := filepath.Join(l.SkillsDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A store skill symlinked to a directory elsewhere (a dev checkout) is a skill and stays linked from every CLI.
func TestSymlinkedStoreSkillIsLinked(t *testing.T) {
	l := testLayout(t)
	ext := filepath.Join(t.TempDir(), "dev-skill")
	if err := os.MkdirAll(ext, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ext, "SKILL.md"), []byte("---\nname: dev\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ext, filepath.Join(l.SkillsDir(), "dev")); err != nil {
		t.Fatal(err)
	}
	if names, err := l.Skills(); err != nil || len(names) != 1 || names[0] != "dev" {
		t.Fatalf("Skills() = %v, %v; want [dev]", names, err)
	}
	target := t.TempDir()
	m := &Manifest{}
	for run, want := range []string{"linked", "kept"} {
		actions, err := l.SyncSkills("claude", target, m, false)
		if err != nil || len(actions) != 1 || actions[0].Action != want {
			t.Fatalf("run %d: actions = %+v, %v; want one %q", run, actions, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "dev", "SKILL.md")); err != nil {
		t.Errorf("linked skill does not resolve: %v", err)
	}
	if fp := l.skillFingerprint("dev"); strings.HasSuffix(fp, "-0") {
		t.Errorf("fingerprint %q ignores the linked directory's files", fp)
	}
}

func TestSyncSkillsLinksAndIsIdempotent(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	addSkill(t, l, "beta")
	target := t.TempDir()
	m := &Manifest{}

	actions, err := l.SyncSkills("claude", target, m, false)
	if err != nil {
		t.Fatal(err)
	}
	linked := 0
	for _, a := range actions {
		if a.Action == "linked" {
			linked++
		}
	}
	if linked != 2 {
		t.Fatalf("linked %d, want 2 (%+v)", linked, actions)
	}
	if owned, _ := l.ownsLink(filepath.Join(target, "alpha")); !owned {
		t.Error("alpha link not owned by store")
	}

	// Second run: everything kept, nothing re-linked.
	actions, err = l.SyncSkills("claude", target, m, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actions {
		if a.Action != "kept" {
			t.Errorf("second sync not idempotent: %+v", a)
		}
	}
}

func TestSyncSkillsRespectsDisables(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	target := t.TempDir()

	m := &Manifest{}
	m.Skills.Disabled = []string{"claude:alpha"}
	if _, err := l.SyncSkills("claude", target, m, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(target, "alpha")); !os.IsNotExist(err) {
		t.Error("disabled skill was linked")
	}

	// Re-enabling links it; disabling again unlinks it.
	m.Skills.Disabled = nil
	if _, err := l.SyncSkills("claude", target, m, false); err != nil {
		t.Fatal(err)
	}
	m.Skills.Disabled = []string{"alpha"}
	if _, err := l.SyncSkills("claude", target, m, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(target, "alpha")); !os.IsNotExist(err) {
		t.Error("disable did not unlink")
	}
}

func TestSyncSkillsNeverTouchesForeignEntries(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	target := t.TempDir()
	foreign := filepath.Join(target, "alpha")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(foreign, "hands-off.txt")
	if err := os.WriteFile(sentinel, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	actions, err := l.SyncSkills("claude", target, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range actions {
		if a.Action == "skipped-foreign" && a.Skill == "alpha" {
			found = true
		}
	}
	if !found {
		t.Errorf("foreign collision not reported: %+v", actions)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatal("foreign content was touched:", err)
	}
}

func TestImportSkills(t *testing.T) {
	l := testLayout(t)
	src := t.TempDir()
	skill := filepath.Join(src, "gamma")
	_ = os.MkdirAll(skill, 0o755)
	_ = os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: gamma\n---"), 0o644)
	_ = os.WriteFile(filepath.Join(skill, "extra.py"), []byte("print(1)"), 0o644)
	// A symlinked skill (like an entry of ~/.codex/skills) must resolve.
	real := filepath.Join(src, ".hidden-real")
	_ = os.MkdirAll(real, 0o755)
	_ = os.WriteFile(filepath.Join(real, "SKILL.md"), []byte("---\nname: delta\n---"), 0o644)
	_ = os.Symlink(real, filepath.Join(src, "delta"))

	results, err := l.ImportSkills(src)
	if err != nil {
		t.Fatal(err)
	}
	imported := map[string]bool{}
	for _, r := range results {
		if r.Action == "imported" {
			imported[r.Skill] = true
		}
	}
	if !imported["gamma"] || !imported["delta"] {
		t.Fatalf("imports missing: %+v", results)
	}
	if _, err := os.Stat(filepath.Join(l.SkillsDir(), "gamma", "extra.py")); err != nil {
		t.Error("sidecar file not copied")
	}
	if _, err := os.Stat(filepath.Join(l.SkillsDir(), "delta", "SKILL.md")); err != nil {
		t.Error("symlinked skill not resolved+copied")
	}

	// Re-import: everything reports exists, nothing overwritten.
	results, _ = l.ImportSkills(src)
	for _, r := range results {
		if r.Action == "imported" {
			t.Errorf("re-import not idempotent: %+v", r)
		}
	}
}

func TestSyncSkillsAdoptsIdenticalForeignEntry(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	target := t.TempDir()
	foreign := filepath.Join(target, "alpha")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	// Identical content to store alpha
	if err := os.WriteFile(filepath.Join(foreign, "SKILL.md"), []byte("---\nname: alpha\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}

	actions, err := l.SyncSkills("claude", target, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range actions {
		if a.Action == "linked" && a.Skill == "alpha" {
			found = true
		}
	}
	if !found {
		t.Errorf("identical foreign skill was not converted to link: %+v", actions)
	}
	// Verify it is now a symlink owned by the store
	if owned, _ := l.ownsLink(foreign); !owned {
		t.Errorf("foreign directory was not replaced with a store symlink")
	}
}

func TestSyncSkillsReconcileReplacesDifferentForeignEntry(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	target := t.TempDir()
	foreign := filepath.Join(target, "alpha")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	// Different content
	if err := os.WriteFile(filepath.Join(foreign, "SKILL.md"), []byte("completely different content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without reconcile: skipped-foreign
	actions, err := l.SyncSkills("claude", target, &Manifest{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if actions[0].Action != "skipped-foreign" {
		t.Errorf("without reconcile, got action: %s, want skipped-foreign", actions[0].Action)
	}

	// With reconcile: replaced with symlink, backed up
	actions, err = l.SyncSkills("claude", target, &Manifest{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if actions[0].Action != "linked" {
		t.Errorf("with reconcile, got action: %s, want linked", actions[0].Action)
	}
	if owned, _ := l.ownsLink(foreign); !owned {
		t.Errorf("foreign directory was not replaced with a store symlink after reconcile")
	}
	// Check backup was created
	backups, err := os.ReadDir(l.BackupsDir())
	if err != nil || len(backups) == 0 {
		t.Errorf("expected backup in %s, got err: %v, count: %d", l.BackupsDir(), err, len(backups))
	}
}

func TestSyncSkillsIgnoresDSStore(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	target := t.TempDir()
	foreign := filepath.Join(target, "alpha")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	// Identical content + .DS_Store file in foreign directory
	if err := os.WriteFile(filepath.Join(foreign, "SKILL.md"), []byte("---\nname: alpha\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, ".DS_Store"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}

	actions, err := l.SyncSkills("claude", target, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range actions {
		if a.Action == "linked" && a.Skill == "alpha" {
			found = true
		}
	}
	if !found {
		t.Errorf("identical foreign skill with .DS_Store was not converted to link: %+v", actions)
	}
}

func TestAdoptSkillsCreatesBackup(t *testing.T) {
	l := testLayout(t)
	cliDir := t.TempDir()
	sourceSkill := filepath.Join(cliDir, "beta")
	if err := os.MkdirAll(sourceSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceSkill, "SKILL.md"), []byte("beta content"), 0o644); err != nil {
		t.Fatal(err)
	}

	adoptable := Adoptable{
		Kind:  "skill",
		CLI:   "claude",
		Name:  "beta",
		Path:  sourceSkill,
		entry: sourceSkill,
	}

	adopted, err := l.Adopt([]Adoptable{adoptable})
	if err != nil {
		t.Fatal(err)
	}
	if len(adopted) != 1 {
		t.Fatalf("expected 1 adopted, got %d", len(adopted))
	}

	// Verify backup was created
	backups, err := os.ReadDir(l.BackupsDir())
	if err != nil || len(backups) == 0 {
		t.Fatalf("expected backup in %s, got none", l.BackupsDir())
	}

	// Verify original path is now a symlink pointing to store
	if owned, _ := l.ownsLink(sourceSkill); !owned {
		t.Errorf("source skill %s was not replaced with store symlink", sourceSkill)
	}
}

func TestUnlinkSkillsRemovesOnlyOwnedLinks(t *testing.T) {
	l := testLayout(t)
	writeSkillDir(t, l.SkillsDir(), "alpha", "# a\n")
	legacy := t.TempDir()
	if err := os.Symlink(filepath.Join(l.SkillsDir(), "alpha"), filepath.Join(legacy, "alpha")); err != nil {
		t.Fatal(err)
	}
	writeSkillDir(t, legacy, "learn", "# mine\n")

	acts, err := l.UnlinkSkills("codex", legacy, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 || acts[0].Skill != "alpha" {
		t.Errorf("actions = %v, want alpha unlinked", acts)
	}
	if _, err := os.Lstat(filepath.Join(legacy, "alpha")); !os.IsNotExist(err) {
		t.Error("owned link left in legacy dir")
	}
	if _, err := os.Stat(filepath.Join(legacy, "learn", "SKILL.md")); err != nil {
		t.Error("user's own skill in legacy dir was touched")
	}
}

func TestImportSkillsRefusesInvalidNamesAndLeavesNoStaging(t *testing.T) {
	l := testLayout(t)
	src := t.TempDir()
	for _, n := range []string{"Bad Name", "ok-skill"} {
		_ = os.MkdirAll(filepath.Join(src, n), 0o755)
		_ = os.WriteFile(filepath.Join(src, n, "SKILL.md"), []byte("---\nname: x\n---"), 0o644)
	}
	results, err := l.ImportSkills(src)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range results {
		got[r.Skill] = r.Action
	}
	if got["Bad Name"] != "error" || got["ok-skill"] != "imported" {
		t.Fatalf("results: %v", got)
	}
	if _, err := os.Stat(filepath.Join(l.SkillsDir(), "Bad Name")); err == nil {
		t.Error("invalid name copied into the store")
	}
	if m, _ := filepath.Glob(filepath.Join(l.Root, ".adopt-*")); len(m) != 0 {
		t.Errorf("staging left behind: %v", m)
	}
}

func TestCreateSkillQuotesDescriptionThatBreaksYAML(t *testing.T) {
	l := testLayout(t)
	path, err := l.CreateSkill("quoted", "Use when: the build fails # really\nsecond line")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	want := `description: "Use when: the build fails # really\nsecond line"`
	if !strings.Contains(string(data), want) {
		t.Errorf("frontmatter not quoted:\n%s", data)
	}
	path, _ = l.CreateSkill("plain", "Use for plain things")
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "description: Use for plain things\n") {
		t.Errorf("plain description was quoted:\n%s", data)
	}
}

func TestSyncSkillsReplacesDanglingForeignLink(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	target := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone", "alpha")
	if err := os.Symlink(gone, filepath.Join(target, "alpha")); err != nil {
		t.Fatal(err)
	}
	actions, err := l.SyncSkills("claude", target, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if owned, _ := l.ownsLink(filepath.Join(target, "alpha")); !owned {
		t.Fatal("dangling foreign link was left in place instead of relinked to the store")
	}
	if len(actions) != 1 || actions[0].Detail != "replaced dangling link (backup created)" {
		t.Errorf("actions = %+v", actions)
	}
	saved, _ := filepath.Glob(filepath.Join(l.BackupsDir(), "*", "alpha.symlink"))
	if len(saved) != 1 {
		t.Fatalf("no backup of the dangling link: %v", saved)
	}
	if data, _ := os.ReadFile(saved[0]); string(data) != gone+"\n" {
		t.Errorf("backup = %q, want the link target", data)
	}
}

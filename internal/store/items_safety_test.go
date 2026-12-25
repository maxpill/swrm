// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

type flakyPluginAdapter struct {
	fakeSyncAdapter
	plugins []adapter.Plugin
	fail    *bool
}

func (p flakyPluginAdapter) Plugins() ([]adapter.Plugin, error) {
	if *p.fail {
		return nil, errors.New("settings.json unreadable")
	}
	return p.plugins, nil
}

func syncOK(t *testing.T, l Layout, reg adapter.Registry, opts SyncOptions) SyncReport {
	t.Helper()
	opts.Registry = reg
	rep, err := l.Sync(context.Background(), opts)
	if err != nil || len(rep.Errs) > 0 {
		t.Fatalf("sync: %v %v", err, rep.Errs)
	}
	return rep
}

func claudeCommandsRegistry(dir string) adapter.Registry {
	return adapter.MustNewRegistry(fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
		Commands: adapter.CommandsSpec{Dir: dir, Format: adapter.CommandsClaudeMD},
	}})
}

func TestSymlinkedCommandIsNeverWrittenThrough(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	body := "---\ndescription: hi\n---\nSay hi\n"
	writeFile(t, l.CommandPath("hello"), body)
	dir := filepath.Join(t.TempDir(), "commands")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "hello.md")
	if err := os.Symlink(l.CommandPath("hello"), link); err != nil {
		t.Fatal(err)
	}
	reg := claudeCommandsRegistry(dir)
	for i := 1; i <= 3; i++ {
		rep := syncOK(t, l, reg, SyncOptions{})
		for _, line := range rep.Lines {
			if strings.Contains(line, "hello") {
				t.Errorf("sync %d reported %q", i, line)
			}
		}
		if got := read(t, l.CommandPath("hello")); got != body {
			t.Fatalf("sync %d wrote through the link: %q", i, got)
		}
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced without --reconcile")
	}

	syncOK(t, l, reg, SyncOptions{Reconcile: true})
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("--reconcile left the link in place")
	}
	if got := read(t, link); !isManaged(got) || stripMarker(got) != body {
		t.Errorf("replaced file = %q", got)
	}
	if got := read(t, l.CommandPath("hello")); got != body {
		t.Errorf("store file changed: %q", got)
	}
}

func TestUnreadableStoreCommandAndSkillKeepTheirLinks(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	writeFile(t, l.CommandPath("deploy"), "---\ndescription: d\n---\nDeploy\n")
	external := filepath.Join(t.TempDir(), "ext")
	writeFile(t, filepath.Join(external, "SKILL.md"), "---\nname: ext\ndescription: e\n---\nx\n")
	if err := os.Symlink(external, filepath.Join(l.SkillsDir(), "ext")); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(t.TempDir(), "skills")
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
		SkillsDir: skills,
		Commands:  adapter.CommandsSpec{Format: adapter.CommandsAsSkills},
	}})
	syncOK(t, l, reg, SyncOptions{})
	for _, n := range []string{"deploy", "ext"} {
		if _, err := os.Lstat(filepath.Join(skills, n)); err != nil {
			t.Fatalf("%s not linked: %v", n, err)
		}
	}

	if err := os.Chmod(l.CommandPath("deploy"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(l.CommandPath("deploy"), 0o644) })
	if err := os.RemoveAll(external); err != nil {
		t.Fatal(err)
	}
	rep := syncOK(t, l, reg, SyncOptions{})
	for _, n := range []string{"deploy", "ext"} {
		if _, err := os.Lstat(filepath.Join(skills, n)); err != nil {
			t.Errorf("%s was unlinked while unreadable", n)
		}
	}
	if _, err := os.Stat(filepath.Join(l.commandSkillDir("deploy"), "SKILL.md")); err != nil {
		t.Errorf("render of the unreadable command was removed: %v", err)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "ext") {
		t.Errorf("no note for the unreadable skill: %v", rep.Notes)
	}
	for _, line := range rep.Lines {
		if strings.Contains(line, "unlinked") {
			t.Errorf("line %q", line)
		}
	}
}

func TestAdoptReplacesAStubStoreSkill(t *testing.T) {
	l := testLayout(t)
	if err := os.MkdirAll(filepath.Join(l.SkillsDir(), "foo"), 0o755); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(t.TempDir(), "foo")
	writeFile(t, filepath.Join(cli, "SKILL.md"), "---\nname: foo\n---\nreal\n")
	adopted, err := l.Adopt([]Adoptable{{Kind: "skill", CLI: "claude", Name: "foo", Path: cli, entry: cli}})
	if err != nil || len(adopted) != 1 {
		t.Fatalf("adopted %v, err %v", adopted, err)
	}
	if got := read(t, filepath.Join(l.SkillDir("foo"), "SKILL.md")); !strings.Contains(got, "real") {
		t.Errorf("store skill = %q", got)
	}
	if dest, err := os.Readlink(cli); err != nil || dest != l.SkillDir("foo") {
		t.Errorf("cli entry not linked to the store copy: %q %v", dest, err)
	}
}

func TestCopyDirKeepsADanglingSymlink(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "out")
	writeFile(t, filepath.Join(src, "SKILL.md"), "x")
	if err := os.Symlink("nowhere/at-all", filepath.Join(src, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := copyDir(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "dangling")); err != nil || got != "nowhere/at-all" {
		t.Errorf("link = %q, %v", got, err)
	}
	if _, err := backup(filepath.Join(t.TempDir(), "bk"), src); err != nil {
		t.Errorf("backup of a dir with a dangling link: %v", err)
	}
}

func TestUnreadablePluginListSkipsPluginMaterializationIntoClaude(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	root := t.TempDir()
	plugin := filepath.Join(root, "kit")
	writeFile(t, filepath.Join(plugin, "skills", "pskill", "SKILL.md"), "---\nname: pskill\ndescription: p\n---\nv1\n")
	writeFile(t, filepath.Join(plugin, "commands", "pcmd.md"), "---\ndescription: c\n---\nRun\n")
	claude := filepath.Join(root, "claude")
	fail := false
	reg := adapter.MustNewRegistry(
		flakyPluginAdapter{fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: filepath.Join(claude, "skills"),
			Commands:  adapter.CommandsSpec{Dir: filepath.Join(claude, "commands"), Format: adapter.CommandsClaudeMD},
		}}, plugins: []adapter.Plugin{{Name: "kit", Root: plugin}}, fail: &fail},
		fakeSyncAdapter{id: "opencode", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: filepath.Join(root, "oc", "skills"),
		}},
	)
	syncOK(t, l, reg, SyncOptions{})
	fail = true
	rep := syncOK(t, l, reg, SyncOptions{})
	if _, err := os.Lstat(filepath.Join(claude, "skills", "pskill")); err == nil {
		t.Error("Claude's own plugin skill was linked into Claude")
	}
	if _, err := os.Lstat(filepath.Join(claude, "commands", "pcmd.md")); err == nil {
		t.Error("Claude's own plugin command was written into Claude")
	}
	if _, err := os.Lstat(filepath.Join(root, "oc", "skills", "pskill")); err != nil {
		t.Errorf("other CLIs lost the plugin skill: %v", err)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "not written there") {
		t.Errorf("no note: %v", rep.Notes)
	}
}

func TestMultiLineFrontmatterValuesAreJoined(t *testing.T) {
	d := parseMD("---\nname: x\ndescription: Use this when\n  the user asks\n  for more\nquoted: \"first line\n  second line\"\nsingle: 'a\n  b'\n---\nBody\n")
	if got := d.fields["description"]; got != "Use this when the user asks for more" {
		t.Errorf("description = %q", got)
	}
	if got := d.fields["quoted"]; got != "first line second line" {
		t.Errorf("quoted = %q", got)
	}
	if got := d.fields["single"]; got != "a b" {
		t.Errorf("single = %q", got)
	}
}

func TestUnstattableAgentIsNotAUserDeletion(t *testing.T) {
	dir := t.TempDir()
	f, _ := agentFormat(adapter.AgentsSpec{Dir: dir, Format: adapter.AgentsAgyDir})
	store, base := map[string]string{}, map[string]LockItem{}
	for _, n := range []string{"a", "b", "c"} {
		content := "---\nname: " + n + "\ndescription: d\n---\nbody " + n + "\n"
		store[n] = content
		base[n] = LockItem{Source: HashPayload(content)}
		if n != "a" {
			writeFile(t, f.path(n), f.mark(f.render(n, content), ""))
		}
	}
	writeFile(t, f.path("a"), "x")
	if err := os.Chmod(filepath.Join(dir, "a"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "a"), 0o755) })
	var rep SyncReport
	if gone := pullBackItems("agy", f, base, store, func(string) bool { return false }, 0, &rep); len(gone) != 0 {
		t.Errorf("deleted %v though a's file could not be stat'd", gone)
	}
}

func TestCorruptLockIsKeptBeforeStartingFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "materialize.lock.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(path)
	if err != nil || len(lock.Entries) != 0 {
		t.Fatalf("lock = %v, err %v", lock, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("corrupt lock left in place to be overwritten")
	}
	kept, _ := filepath.Glob(path + ".corrupt-*")
	if len(kept) != 1 || read(t, kept[0]) != "{not json" {
		t.Errorf("kept = %v", kept)
	}
}

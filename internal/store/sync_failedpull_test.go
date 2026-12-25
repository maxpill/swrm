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

func TestFailedPullKeepsASkillDeletionPending(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	syncEnv(t)
	l := testLayout(t)
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	skillsDir, mcpPath := filepath.Join(dir, "skills"), filepath.Join(dir, "claude.json")
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
		SkillsDir: skillsDir,
		MCP:       adapter.MCPConfigSpec{Path: mcpPath, Format: adapter.MCPClaudeCodeJSON, EnvVarSupport: true, ServersKey: "mcpServers"},
	}})
	writeFile(t, l.MCPFile(), "[servers.srv]\ncommand = \"echo\"\n")
	for _, s := range []string{"keep", "drop"} {
		writeFile(t, l.SkillPath(s), "---\nname: "+s+"\ndescription: d\n---\nbody\n")
	}
	run := func() SyncReport {
		t.Helper()
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if rep := run(); len(rep.Errs) > 0 {
		t.Fatal(rep.Errs)
	}

	raw, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, mcpPath, strings.Replace(string(raw), `"echo"`, `"cat"`, 1))
	if err := os.Remove(filepath.Join(skillsDir, "drop")); err != nil {
		t.Fatal(err)
	}
	// servers.toml written through a link into a read-only dir cannot be saved.
	locked := filepath.Join(dir, "locked")
	real := filepath.Join(locked, "servers.toml")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(l.MCPFile(), real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, l.MCPFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if rep := run(); len(rep.Errs) == 0 {
		t.Fatal("the pull was meant to fail")
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "drop")); !os.IsNotExist(err) {
		t.Errorf("the deleted skill was linked again after a failed pull (err %v)", err)
	}

	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if rep := run(); len(rep.Errs) > 0 {
		t.Fatal(rep.Errs)
	}
	if _, err := os.Stat(l.SkillDir("drop")); !os.IsNotExist(err) {
		t.Errorf("the deletion never reached the store (err %v)", err)
	}
}

func TestBaselineSurvivesFailedDetectionOutsidePATH(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_USER_HOME", "")
	bin := filepath.Join(home, ".local", "bin", "swrm-only-local")
	writeFile(t, bin, "#!/bin/sh\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	skillsDir := filepath.Join(t.TempDir(), "skills")
	for _, installed := range []bool{true, false} {
		reg := adapter.MustNewRegistry(fakeBinaryAdapter{id: "x", binary: "swrm-only-local", installed: installed, targets: adapter.ConfigTargets{SkillsDir: skillsDir}})
		if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil || len(rep.Errs) > 0 {
			t.Fatal(err, rep.Errs)
		}
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("x", "skills", skillsDir)) == 0 {
		t.Error("a CLI in ~/.local/bin lost its baseline when its --version timed out")
	}
}

func TestMarkerWithTrailingBlanksIsStillTheBlock(t *testing.T) {
	m := TOMLMarkers
	in := "a = 1\n" + m.Start + "  \nold\n" + m.End + "\t\nb = 2\n"
	if BrokenBlock(in, m) {
		t.Fatal("read as corrupt")
	}
	out, _, err := UpsertBlock(in, "new", m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, m.Start) != 1 || strings.Contains(out, "old") || !strings.Contains(out, "b = 2") {
		t.Errorf("block not replaced in place:\n%s", out)
	}
}

func TestTextGluedToAMarkdownEndMarkerIsKept(t *testing.T) {
	m := MarkdownMarkers
	in := m.Start + "\nold\n" + m.End + "- note\n"
	out, _, err := UpsertBlock(in, "new", m)
	if err != nil {
		t.Fatal(err)
	}
	if want := m.Start + "\nnew\n" + m.End + "- note\n"; out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
}

func TestCancelledDetectionForgetsNoBaseline(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	skillsDir := filepath.Join(t.TempDir(), "skills")
	targets := adapter.ConfigTargets{SkillsDir: skillsDir}
	if _, err := l.Sync(context.Background(), SyncOptions{Registry: adapter.MustNewRegistry(fakeSyncAdapter{id: "x", installed: true, targets: targets})}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := l.Sync(ctx, SyncOptions{Registry: adapter.MustNewRegistry(fakeSyncAdapter{id: "x", targets: targets})}); err == nil {
		t.Error("a cancelled sync reported success")
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("x", "skills", skillsDir)) == 0 {
		t.Error("the cancelled sync forgot the baseline")
	}
}

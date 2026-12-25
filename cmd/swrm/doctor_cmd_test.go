// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/doctor"
	"github.com/maxpill/swrm/internal/store"
)

func TestParseDoctorArgsRejectsUnknownFlags(t *testing.T) {
	if o, err := parseDoctorArgs([]string{"--fix"}); err != nil || !o.Fix {
		t.Errorf("--fix: %v, %v", o.Fix, err)
	}
	if _, err := parseDoctorArgs([]string{"--fxi"}); err == nil {
		t.Error("typo accepted")
	}
}

func TestFixedLinesMatchByNameNotPosition(t *testing.T) {
	before := []doctor.Check{
		{CLI: "claude", Name: "rules", Status: doctor.Warn},
		{CLI: "codex", Name: "rules", Status: doctor.Warn},
	}
	after := []doctor.Check{
		{CLI: "codex", Name: "rules", Status: doctor.OK},
		{CLI: "claude", Name: "rules", Status: doctor.Warn},
		{CLI: "new", Name: "rules", Status: doctor.OK},
	}
	lines := fixedLines(before, after)
	if len(lines) != 1 {
		t.Fatalf("lines = %q, want exactly the codex fix", lines)
	}
}

func doctorFixFixture(t *testing.T) (store.Layout, string) {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho 1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeHome := filepath.Join(root, "home", ".claude")
	t.Setenv("PATH", bin)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	t.Setenv("SWRM_HOME", filepath.Join(root, "swrm"))
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	if err := os.MkdirAll(claudeHome, 0o755); err != nil {
		t.Fatal(err)
	}
	prevReg, prevAll := appRegistry, adapter.All()
	appRegistry = adapter.MustNewRegistry(claude.New())
	adapter.Reset(appRegistry.All())
	t.Cleanup(func() { appRegistry = prevReg; adapter.Reset(prevAll) })
	l := store.Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	return l, claudeHome
}

func addStoreSkill(t *testing.T, l store.Layout, name string) {
	t.Helper()
	if err := os.MkdirAll(l.SkillDir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.SkillDir(name), "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// --fix on a store that never synced leaves the vendor configs alone.
func TestDoctorFixDoesNotRunTheFirstSync(t *testing.T) {
	l, claudeHome := doctorFixFixture(t)
	addStoreSkill(t, l, "deploy")
	out, _, _ := capture(t, func() error { return runDoctor([]string{"--fix"}) })
	if !strings.Contains(out, "not set up") {
		t.Errorf("no setup row:\n%s", out)
	}
	if _, err := os.Stat(l.LockPath()); err == nil {
		t.Error("--fix ran a sync on a store that never synced")
	}
	if _, err := os.Lstat(filepath.Join(claudeHome, "skills", "deploy")); err == nil {
		t.Error("--fix linked a skill into a CLI that was never synced")
	}
}

// The sync --fix runs says what it wrote, not only which checks turned green.
func TestDoctorFixPrintsWhatItsSyncDid(t *testing.T) {
	l, claudeHome := doctorFixFixture(t)
	if _, err := l.Sync(context.Background(), store.SyncOptions{Registry: appRegistry}); err != nil {
		t.Fatal(err)
	}
	addStoreSkill(t, l, "review")
	out, errOut, err := capture(t, func() error { return runDoctor([]string{"--fix"}) })
	if err != nil {
		t.Fatalf("doctor --fix: %v\n%s\n%s", err, out, errOut)
	}
	if _, err := os.Lstat(filepath.Join(claudeHome, "skills", "review")); err != nil {
		t.Fatalf("--fix did not link the skill:\n%s", out)
	}
	if !strings.Contains(out, "review") || !strings.Contains(out, "linked") {
		t.Errorf("--fix did not print the sync's lines:\n%s", out)
	}
}

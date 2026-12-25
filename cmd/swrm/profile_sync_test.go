// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

func profileSyncFixture(t *testing.T, optIn bool) (profile string) {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho 1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "home", ".claude"))
	t.Setenv("SWRM_HOME", filepath.Join(root, "swrm"))
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	if err := os.MkdirAll(filepath.Join(root, "home", ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "home", ".claude", "CLAUDE.md"), []byte("# rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := appRegistry
	appRegistry = adapter.MustNewRegistry(claude.New())
	t.Cleanup(func() { appRegistry = prev })
	l := store.Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if optIn {
		on := true
		m := &store.Manifest{Sync: store.SyncSettings{Auto: &on}}
		if err := m.Save(l.ManifestPath()); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "work")
}

func TestProfileAddWithHomeSyncsItWhenAutoSyncIsOn(t *testing.T) {
	profile := profileSyncFixture(t, true)
	if err := runProfile([]string{"add", "claude@work", "--home", profile}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(profile, "CLAUDE.md"))
	if err != nil || !strings.Contains(string(got), store.MarkdownMarkers.Start) {
		t.Fatalf("profile rules not synced: %v\n%s", err, got)
	}
}

func TestProfileAddWithHomeLeavesItAloneWithoutOptIn(t *testing.T) {
	profile := profileSyncFixture(t, false)
	if err := runProfile([]string{"add", "claude@work", "--home", profile}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profile, "CLAUDE.md")); err == nil {
		t.Fatal("synced without the user having opted in")
	}
}

func TestProfileAddWithoutEnvOrHomeAutoIsolatesAndSyncs(t *testing.T) {
	_ = profileSyncFixture(t, true)
	if err := runProfile([]string{"add", "claude@personal"}); err != nil {
		t.Fatal(err)
	}
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	v, ok := vs.Find("claude", "personal")
	if !ok {
		t.Fatal("variant claude@personal not saved")
	}
	wantHome := variant.DefaultHome("claude", "personal")
	if v.Home != wantHome {
		t.Fatalf("auto Home = %q, want %q", v.Home, wantHome)
	}
	if _, err := os.Stat(filepath.Join(wantHome, "CLAUDE.md")); err != nil {
		t.Fatalf("auto-isolated home not synced: %v", err)
	}
	if err := runProfile([]string{"edit", "claude@personal", "--home", ""}); err == nil {
		t.Fatal("expected error clearing home with no env or token")
	}
}

func TestProfileCopyOfTokenOnlyVariantGetsAHome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := variant.Load()
	if _, err := s.Add(variant.Variant{CLI: "claude", Name: "tok", TokenRef: "keychain:swrm:claude:tok"}); err != nil {
		t.Fatal(err)
	}
	if err := runProfile([]string{"copy", "claude@tok", "claude@tok2"}); err != nil {
		t.Fatal(err)
	}
	got, _ := variant.Load()
	if v, _ := got.Find("claude", "tok2"); v == nil || v.Home != variant.DefaultHome("claude", "tok2") {
		t.Errorf("copy = %+v, want an isolated home", v)
	}
}

func TestProfileEditDescriptionOnlyOnBareVariant(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := variant.Load()
	if _, err := s.Add(variant.Variant{CLI: "cursor", Name: "bare"}); err != nil {
		t.Fatal(err)
	}
	if err := runProfile([]string{"edit", "cursor@bare", "--desc", "label"}); err != nil {
		t.Errorf("description-only edit refused: %v", err)
	}
}

func TestHandoffTargetRefusesAmbiguousVariant(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := variant.Load()
	_, _ = s.Add(variant.Variant{CLI: "claude", Name: "dup", Env: []string{"A=1"}})
	_, _ = s.Add(variant.Variant{CLI: "codex", Name: "dup", Env: []string{"A=1"}})
	if _, err := handoffTarget("dup"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("handoffTarget err = %v", err)
	}
}

func TestUnderDirTreatsDotDotPrefixedChildAsInside(t *testing.T) {
	if !underDir("/w/..cache/x", "/w") {
		t.Error("/w/..cache/x reported outside /w")
	}
	if underDir("/x", "/w") || !underDir("/w", "/w") {
		t.Error("underDir basics broken")
	}
}

func TestUnderDirResolvesSymlinks(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !underDir(filepath.Join(real, "sub"), link) || !underDir(link, real) {
		t.Error("a symlinked directory and its target are one project")
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

func setupTestMemoryEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SWRM_HOME", home)

	storeDir := filepath.Join(home, "store")
	memDir := filepath.Join(storeDir, "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}

	memMD := `# Memory Index

## User

- [Ana](user-founder-profile.md) — Founder profile

## Projects — active

- [Gadget](project-gadget.md) — Gadget store app
`
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte(memMD), 0o644); err != nil {
		t.Fatal(err)
	}

	userMD := `---
name: user-founder-profile
description: "Founder profile"
metadata:
  type: user
---

# User Founder Profile
`
	if err := os.WriteFile(filepath.Join(memDir, "user-founder-profile.md"), []byte(userMD), 0o644); err != nil {
		t.Fatal(err)
	}

	projectMD := `---
name: project-gadget
description: "Gadget store app"
metadata:
  type: project
---

# Gadget

## Open threads

- [ ] Unfinished task
`
	if err := os.WriteFile(filepath.Join(memDir, "project-gadget.md"), []byte(projectMD), 0o644); err != nil {
		t.Fatal(err)
	}

	return memDir
}

func TestRunMemoryDispatch(t *testing.T) {
	setupTestMemoryEnv(t)

	// List
	if err := runMemory([]string{"list"}); err != nil {
		t.Fatalf("runMemory list error: %v", err)
	}
	if err := runMemory([]string{"list", "--json"}); err != nil {
		t.Fatalf("runMemory list --json error: %v", err)
	}
	if err := runMemory([]string{"list", "--type=user"}); err != nil {
		t.Fatalf("runMemory list --type error: %v", err)
	}

	// Show
	if err := runMemory([]string{"show", "project-gadget"}); err != nil {
		t.Fatalf("runMemory show error: %v", err)
	}
	if err := runMemory([]string{"show", "nonexistent"}); err == nil {
		t.Errorf("expected error for nonexistent show")
	}

	// Check
	if err := runMemory([]string{"check"}); err != nil {
		t.Fatalf("runMemory check error: %v", err)
	}
	if err := runMemory([]string{"check", "--fix"}); err != nil {
		t.Fatalf("runMemory check --fix error: %v", err)
	}
	if err := runMemory([]string{"fix"}); err != nil {
		t.Fatalf("runMemory fix error: %v", err)
	}

	// Search
	if err := runMemory([]string{"search", "Founder"}); err != nil {
		t.Fatalf("runMemory search error: %v", err)
	}

	// Sync dry-run
	if err := runMemory([]string{"sync", "--dry-run"}); err != nil {
		t.Fatalf("runMemory sync --dry-run error: %v", err)
	}

	// Unknown subcommand
	if err := runMemory([]string{"foobar"}); err == nil {
		t.Errorf("expected error for unknown subcommand")
	}
}

func TestRunMemoryNew(t *testing.T) {
	memDir := setupTestMemoryEnv(t)

	err := runMemory([]string{"new", "alpha", "--type=project", "--desc=Alpha project description"})
	if err != nil {
		t.Fatalf("runMemory new error: %v", err)
	}

	expectedPath := filepath.Join(memDir, "project-alpha.md")
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("expected created file at %s: %v", expectedPath, err)
	}
}

func TestMemoryTopicPathRejectsPaths(t *testing.T) {
	setupTestMemoryEnv(t)
	for _, name := range []string{"../../etc/passwd", "a/b", `a\b`, "..", ""} {
		if _, err := memoryTopicPath(store.Default(), name); err == nil {
			t.Errorf("memoryTopicPath(%q) accepted a path", name)
		}
	}
	got, err := memoryTopicPath(store.Default(), "gadget")
	if err != nil || filepath.Base(got) != "project-gadget.md" {
		t.Errorf("prefix fallback: %q, %v", got, err)
	}
}

func TestRunMemoryNewStripsMarkdownSuffix(t *testing.T) {
	memDir := setupTestMemoryEnv(t)
	if err := runMemory([]string{"new", "beta.md"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(memDir, "project-beta.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(memDir, "project-beta.md.md")); err == nil {
		t.Error("stray project-beta.md.md created")
	}
}

// Personal Memory is opt-in: a store without MEMORY.md is not a failed audit.
func TestMemoryCheckWithoutMemoryInUse(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := store.Default().Init(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"check"}, {"fix"}, {"check", "--json"}} {
		out, _, err := capture(t, func() error { return runMemory(args) })
		if err != nil {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
		want := "swrm memory new"
		if args[len(args)-1] == "--json" {
			want = "[]"
		}
		if !strings.Contains(out, want) {
			t.Errorf("%v printed %q, want %q", args, out, want)
		}
	}
}

func activeMemory(t *testing.T) store.Layout {
	t.Helper()
	l := store.Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.MemoryDir(), "MEMORY.md"), []byte("# Memory Index\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return l
}

// `swrm sync` links a profile home's memory-global; `swrm memory sync` must too.
func TestMemorySyncLinksProfileHomes(t *testing.T) {
	_ = profileSyncFixture(t, false)
	l := activeMemory(t)
	work := filepath.Join(t.TempDir(), "work")
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Add(variant.Variant{CLI: "claude", Name: "work", Home: work}); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := capture(t, func() error { return runMemory([]string{"sync"}) }); err != nil {
		t.Fatalf("memory sync: %v\n%s\n%s", err, out, errOut)
	}
	for _, link := range []string{filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "memory-global"), filepath.Join(work, "memory-global")} {
		if !store.SameFile(link, l.MemoryDir()) {
			t.Errorf("%s is not linked to the store's memory", link)
		}
	}
}

type hangingDetect struct {
	adapter.Adapter
	started chan struct{}
	release chan struct{}
}

func (h hangingDetect) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: "hang"} }

func (h hangingDetect) Detect(ctx context.Context) (adapter.Detection, error) {
	close(h.started)
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return adapter.Detection{}, ctx.Err()
}

// A CLI whose --version hangs must not hold the sync lock: every store edit waits on it.
func TestMemorySyncAsksTheCLIsBeforeTakingTheLock(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	l := activeMemory(t)
	h := hangingDetect{started: make(chan struct{}), release: make(chan struct{})}
	prev := appRegistry
	appRegistry = adapter.MustNewRegistry(h)
	t.Cleanup(func() { appRegistry = prev })
	done := make(chan error, 1)
	go func() { done <- runMemory([]string{"sync"}) }()
	<-h.started
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := l.Locked(ctx, func() error { return nil })
	close(h.release)
	if err != nil {
		t.Errorf("the sync lock was held while a CLI's version check hung: %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("memory sync: %v", err)
	}
}

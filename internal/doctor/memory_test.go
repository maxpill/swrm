// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

func TestStoreMemoryCheck(t *testing.T) {
	root := t.TempDir()
	l := store.Layout{Root: root}
	memDir := l.MemoryDir()

	// No memory, then an empty dir as Init leaves it -> Skip, never a failure
	chk := storeMemoryCheck(l)
	if chk.Status != Skip {
		t.Errorf("expected Skip for missing dir, got %v", chk.Status)
	}
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if chk = storeMemoryCheck(l); chk.Status != Skip {
		t.Errorf("expected Skip for an empty dir, got %v: %s", chk.Status, chk.Detail)
	}

	memMD := `# Memory Index

## User

- [Ana](user-ana.md) — Ana profile
`
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte(memMD), 0o644); err != nil {
		t.Fatal(err)
	}
	topic := `---
name: user-ana
description: "Ana profile"
metadata:
  type: user
---

# Ana
`
	if err := os.WriteFile(filepath.Join(memDir, "user-ana.md"), []byte(topic), 0o644); err != nil {
		t.Fatal(err)
	}

	chk = storeMemoryCheck(l)
	if chk.Status != OK {
		t.Errorf("expected OK for valid memory, got %v: %s", chk.Status, chk.Detail)
	}
	if !strings.Contains(chk.Detail, "1 topics in sync") {
		t.Errorf("unexpected detail: %s", chk.Detail)
	}
}

func TestMemoryCheck(t *testing.T) {
	root := t.TempDir()
	l := store.Layout{Root: root}
	memDir := l.MemoryDir()
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cliDir := t.TempDir()
	targetLink := filepath.Join(cliDir, "memory-global")
	targets := adapter.ConfigTargets{MemoryDir: targetLink}

	// 0. No MEMORY.md -> memory not in use -> Skip
	if chk := memoryCheck(l, "claude", targets); chk.Status != Skip {
		t.Errorf("expected Skip without MEMORY.md, got %v: %s", chk.Status, chk.Detail)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("# Memory Index\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Missing target -> Warn + TreatmentSync
	chk := memoryCheck(l, "claude", targets)
	if chk.Status != Warn || chk.Treatment != TreatmentSync {
		t.Errorf("expected Warn with TreatmentSync for missing link, got %v / %v", chk.Status, chk.Treatment)
	}

	// 2. Symlinked to canonical -> OK
	if err := os.Symlink(memDir, targetLink); err != nil {
		t.Fatal(err)
	}
	chk = memoryCheck(l, "claude", targets)
	if chk.Status != OK {
		t.Errorf("expected OK for synced link, got %v: %s", chk.Status, chk.Detail)
	}

	// 3. Broken symlink -> Fail + TreatmentSync
	_ = os.Remove(targetLink)
	_ = os.Symlink("/tmp/nonexistent-xyz-random", targetLink)
	chk = memoryCheck(l, "claude", targets)
	if chk.Status != Fail || chk.Treatment != TreatmentSync {
		t.Errorf("expected Fail with TreatmentSync for broken link, got %v / %v", chk.Status, chk.Treatment)
	}

	// 4. Non-symlinked real directory -> Warn, and no fix doctor --fix could
	// apply: only --reconcile replaces it.
	_ = os.Remove(targetLink)
	if err := os.MkdirAll(targetLink, 0o755); err != nil {
		t.Fatal(err)
	}
	chk = memoryCheck(l, "claude", targets)
	if chk.Status != Warn || chk.Treatment == TreatmentSync {
		t.Errorf("expected Warn without TreatmentSync for foreign directory, got %v / %v", chk.Status, chk.Treatment)
	}
}

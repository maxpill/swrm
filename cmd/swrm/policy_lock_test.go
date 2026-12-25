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

	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/store"
)

func TestPolicyAddWaitsForARunningSync(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	l := store.Default()
	unlock, err := filelock.Acquire(context.Background(), filepath.Join(l.Root, ".sync.lock"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- runPolicyAdd(l, []string{"--id", "x", "--deny", "--match", "rm -rf /*"})
	}()
	select {
	case err := <-done:
		t.Fatalf("policy add ran while a sync held the lock (err: %v)", err)
	case <-time.After(150 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := runPolicyRemove(l, []string{"x"}); err != nil {
		t.Fatal(err)
	}
}

func blockedWhileSyncLocked(t *testing.T, run func() error) {
	t.Helper()
	l := store.Default()
	if err := os.MkdirAll(l.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	unlock, err := filelock.Acquire(context.Background(), filepath.Join(l.Root, ".sync.lock"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		t.Fatalf("command ran while a sync held the lock (err: %v)", err)
	case <-time.After(150 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestMCPAddAndSyncAutoWaitForARunningSync(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	blockedWhileSyncLocked(t, func() error { return runMCPAdd([]string{"x", "--cmd", "echo"}, false) })
	blockedWhileSyncLocked(t, func() error { return setSyncAuto(store.Default(), true) })
}

func TestMCPAddRefusesDuplicateInsideTheLock(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := runMCPAdd([]string{"x", "--cmd", "echo"}, false); err != nil {
		t.Fatal(err)
	}
	if err := runMCPAdd([]string{"x", "--cmd", "other"}, false); err == nil {
		t.Fatal("duplicate add accepted")
	}
}

func TestSkillEditRejectsBadName(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := runSkillEdit([]string{"../x"}); err == nil || !strings.Contains(err.Error(), "not a skill name") {
		t.Errorf("err = %v", err)
	}
}

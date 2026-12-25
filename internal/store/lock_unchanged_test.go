// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"testing"
	"time"
)

// Every launch may sync; one that changes nothing must not rewrite the lock.
func TestSyncLeavesAnUnchangedLockFileAlone(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"probe": {Command: "probe"}}, "deploy")
	w.sync(SyncOptions{})
	w.sync(SyncOptions{})
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(w.l.LockPath(), old, old); err != nil {
		t.Fatal(err)
	}
	w.sync(SyncOptions{})
	st, err := os.Stat(w.l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(old) {
		t.Error("a sync that changed nothing rewrote materialize.lock.json")
	}
}

func TestLockSaveWritesWhatChanged(t *testing.T) {
	path := t.TempDir() + "/lock.json"
	l, err := LoadLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a first sync with nothing to record left no lock, the sign it ran: %v", err)
	}
	l.Record("claude", "rules", "/a", "one")
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	l.Record("claude", "rules", "/a", "two")
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := got.Find("claude", "rules", "/a"); !ok || e.Hash != HashPayload("two") {
		t.Errorf("saved lock = %+v", got.Entries)
	}
}

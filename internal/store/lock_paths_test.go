// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockKeepsBaselinesPerPath(t *testing.T) {
	var l Lock
	a := map[string]LockItem{"a": {}}
	b := map[string]LockItem{"b": {}}
	l.SetBaseline("claude", "mcp", "/home/.claude.json", a)
	l.SetBaseline("claude", "mcp", "/work/.claude.json", b)
	if got := l.Baseline("claude", "mcp", "/home/.claude.json"); len(got) != 1 {
		t.Fatalf("default baseline lost: %v", got)
	}
	if _, ok := l.Baseline("claude", "mcp", "/work/.claude.json")["b"]; !ok {
		t.Fatal("work baseline lost")
	}
	if _, ok := l.Baseline("claude", "mcp", "/home/.claude.json")["a"]; !ok {
		t.Fatal("default baseline overwritten by the other home")
	}
}

func TestLockRecordsHashPerPath(t *testing.T) {
	var l Lock
	l.Record("claude", "rules", "/a/CLAUDE.md", "one")
	l.Record("claude", "rules", "/b/CLAUDE.md", "two")
	if len(l.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(l.Entries))
	}
	l.Set("claude", "rules", "/b/CLAUDE.md", "")
	if len(l.Entries) != 1 || l.Entries[0].Path != "/a/CLAUDE.md" {
		t.Fatalf("Set removed the wrong entry: %+v", l.Entries)
	}
}

func TestLockAdoptsPathlessEntry(t *testing.T) {
	l := Lock{Entries: []LockEntry{{CLI: "claude", Kind: "mcp", Items: map[string]LockItem{"x": {}}}}}
	l.SetBaseline("claude", "mcp", "/p", map[string]LockItem{"x": {}})
	if len(l.Entries) != 1 || l.Entries[0].Path != "/p" {
		t.Fatalf("%+v", l.Entries)
	}
}

// Lock lookups are keyed by path too, so a profile home's hash is never compared with the default home's.
func TestLockFindIsKeyedByPath(t *testing.T) {
	var l Lock
	l.Record("claude", "rules", "/profile/CLAUDE.md", "profile")
	l.Record("claude", "rules", "/home/CLAUDE.md", "home")
	e, ok := l.Find("claude", "rules", "/home/CLAUDE.md")
	if !ok || e.Hash != HashPayload("home") {
		t.Fatalf("Find returned %+v for the default home", e)
	}
	if _, ok := l.Find("claude", "rules", "/never/synced.md"); ok {
		t.Error("a file never synced read as synced because another home was")
	}
}

func TestLockSavedPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock.json")
	if err := (&Lock{}).Save(path); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("lock mode %v, %v; it holds MCP args and URLs", st.Mode(), err)
	}
}

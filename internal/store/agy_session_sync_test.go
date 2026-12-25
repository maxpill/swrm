// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
)

// fakeClaudeOnPath makes Detect report claude installed without running the real one.
func fakeClaudeOnPath(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho 2.1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
}

func claudeOnlySync(t *testing.T, l store.Layout) store.SyncReport {
	t.Helper()
	reg, err := adapter.NewRegistry(claude.New())
	if err != nil {
		t.Fatal(err)
	}
	rep, err := l.Sync(context.Background(), store.SyncOptions{Registry: reg, SwrmBinary: "/usr/local/bin/swrm"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) > 0 {
		t.Fatalf("errs: %v", rep.Errs)
	}
	return rep
}

func mcpServersIn(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	s, _ := doc["mcpServers"].(map[string]any)
	return s
}

// A sync inside an agy profile session (HOME = the profile) must target the real homes and keep their baselines.
func TestSyncInsideAnAgyProfileKeepsTheRealHomesBaselines(t *testing.T) {
	real := t.TempDir()
	t.Setenv("HOME", real)
	t.Setenv("SWRM_HOME", filepath.Join(real, ".config", "swrm"))
	fakeClaudeOnPath(t)
	l := store.Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(real, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(real, ".claude", "CLAUDE.md"), []byte("# rules\n"), 0o644)
	defs := &store.MCPDefs{Servers: map[string]store.MCPDef{
		"a": {Command: "echo", Args: []string{"a"}},
		"b": {Command: "echo", Args: []string{"b"}},
		"c": {Command: "echo", Args: []string{"c"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	realMCP := filepath.Join(real, ".claude.json")

	claudeOnlySync(t, l)
	lock, _ := store.LoadLock(l.LockPath())
	if n := len(lock.Baseline("claude", "mcp", realMCP)); n != 3 {
		t.Fatalf("baseline after first sync = %d, want 3", n)
	}

	// An agy profile launch: HOME is the profile, its .claude links the real one.
	agy := filepath.Join(config.Home(), "accounts", "antigravity", "p")
	if err := os.MkdirAll(agy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, ".claude"), filepath.Join(agy, ".claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", agy)
	t.Setenv("SWRM_USER_HOME", real) // what the agy profile launch exports
	claudeOnlySync(t, l)
	if _, err := os.Stat(filepath.Join(agy, ".claude.json")); err == nil {
		t.Errorf("sync inside the agy profile wrote a second Claude MCP file in it")
	}
	t.Setenv("HOME", real)
	t.Setenv("SWRM_USER_HOME", "")
	lock, _ = store.LoadLock(l.LockPath())
	if n := len(lock.Baseline("claude", "mcp", realMCP)); n != 3 {
		t.Errorf("real ~/.claude.json baseline after a sync inside the agy profile = %d items, want 3", n)
	}

	// A deletion in the real Claude must still reach the store.
	data, _ := os.ReadFile(realMCP)
	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	delete(doc["mcpServers"].(map[string]any), "c")
	out, _ := json.Marshal(doc)
	_ = os.WriteFile(realMCP, out, 0o644)

	rep := claudeOnlySync(t, l)
	if _, back := mcpServersIn(t, realMCP)["c"]; back {
		t.Errorf("deletion of c in ~/.claude.json was reverted; lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
	got, _ := l.LoadMCPDefs()
	if _, ok := got.Servers["c"]; ok {
		t.Error("deleted server c is still in the store")
	}
}

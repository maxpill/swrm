// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// cancelWhen cancels the sync the first time when holds, from inside the
// engine's own ConfigTargets calls.
type cancelWhen struct {
	syncStub
	when   func() bool
	cancel context.CancelFunc
}

func (c cancelWhen) ConfigTargets() adapter.ConfigTargets {
	if c.when() {
		c.cancel()
	}
	return c.t
}

func (w *twoWay) targets(id string) adapter.ConfigTargets {
	w.t.Helper()
	a, ok := w.reg.ByID(id)
	if !ok {
		w.t.Fatalf("no %s in the registry", id)
	}
	return a.ConfigTargets()
}

// A sync killed after its pull is saved must leave the baselines current, or the next sync reverts a fresh CLI edit.
func TestInterruptedSyncAfterAPullDoesNotRevertTheNextCLIEdit(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(setArgs("x", "2"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pulled := func() bool { return slices.Equal(w.store()["x"].Args, []string{"2"}) }
	interrupted := syncRegistry(t,
		syncStub{id: "claude", t: w.targets("claude")},
		cancelWhen{syncStub: syncStub{id: "codex", t: w.targets("codex")}, when: pulled, cancel: cancel},
	)
	if _, err := w.l.Sync(ctx, SyncOptions{Registry: interrupted}); err == nil {
		t.Fatal("sync was not interrupted")
	}
	if !pulled() {
		t.Fatal("the pull was not saved before the interruption")
	}

	w.editClaude(setArgs("x", "3"))
	rep := w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"3"}) {
		t.Fatalf("store args = %q, want claude's new edit; notes: %q", got, rep.Notes)
	}
	if !strings.Contains(w.codexText(), `args = ["3"]`) {
		t.Fatalf("codex did not get the edit:\n%s", w.codexText())
	}
}

func TestFailedWriteInOneCLIDoesNotFreezeEditsInAnother(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	dir := filepath.Dir(w.codex)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	defs := w.store()
	defs["x"] = MCPDef{Command: "run", Args: []string{"2"}}
	if err := (&MCPDefs{Servers: defs}).Save(w.l); err != nil {
		t.Fatal(err)
	}
	rep, err := w.l.Sync(context.Background(), SyncOptions{Registry: w.reg})
	if err != nil || len(rep.Errs) == 0 {
		t.Fatalf("want a codex error, got %v %v", err, rep.Errs)
	}

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w.editClaude(setArgs("x", "3"))
	w.sync(SyncOptions{})
	if got := w.store()["x"]; !slices.Equal(got.Args, []string{"3"}) {
		t.Fatalf("store = %+v, want the edit made in claude", got)
	}
}

type cancelAfterFile struct {
	syncStub
	file   string
	cancel context.CancelFunc
}

func (c cancelAfterFile) ConfigTargets() adapter.ConfigTargets {
	if _, err := os.Stat(c.file); err == nil {
		c.cancel()
	}
	return c.t
}

func TestInterruptedSyncKeepsTheBaselineOfCLIsAlreadyWritten(t *testing.T) {
	l := testLayout(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{"x": {Command: "run"}}}).Save(l); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	claude := adapter.MCPConfigSpec{Path: filepath.Join(dir, "claude.json"), Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"}
	codex := adapter.MCPConfigSpec{Path: filepath.Join(dir, "config.toml"), Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{MCP: claude}},
		cancelAfterFile{syncStub: syncStub{id: "codex", t: adapter.ConfigTargets{MCP: codex}}, file: claude.Path, cancel: cancel},
	)
	if _, err := l.Sync(ctx, SyncOptions{Registry: reg}); err == nil {
		t.Fatal("sync was not interrupted")
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("claude", "mcp", claude.Path)) == 0 {
		t.Fatal("claude was written but its baseline was not saved")
	}
	if _, err := os.Stat(codex.Path); err == nil {
		t.Fatal("codex was written after cancel")
	}
}

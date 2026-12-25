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

func TestTwoWayOneItemWipeIsAReset(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}}, "foo")
	w.editClaude(func(s map[string]any) { delete(s, "x") })
	_ = os.Remove(filepath.Join(w.skillA, "foo"))

	rep := w.sync(SyncOptions{})
	if _, ok := w.store()["x"]; !ok {
		t.Fatal("the only server was deleted from the store by a wiped CLI")
	}
	if skills, _ := w.l.Skills(); !slices.Equal(skills, []string{"foo"}) {
		t.Fatalf("the only skill was deleted from the store: %v", skills)
	}
	if !strings.Contains(w.codexText(), `mcp_servers."x"`) {
		t.Fatalf("x removed from codex:\n%s", w.codexText())
	}
	if len(rep.Notes) < 2 {
		t.Errorf("resets not reported: %q", rep.Notes)
	}
}

func TestTwoWayResetCountsOnlyItemsStillInTheStore(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}, "y": {Command: "y"}, "z": {Command: "z"}})
	defs, _ := w.l.LoadMCPDefs()
	delete(defs.Servers, "z")
	if err := defs.Save(w.l); err != nil {
		t.Fatal(err)
	}
	w.editClaude(func(s map[string]any) { delete(s, "x"); delete(s, "y"); delete(s, "z") })

	w.sync(SyncOptions{})
	if got := w.store(); len(got) != 2 {
		t.Fatalf("a reset after a store removal propagated deletions: %v", got)
	}
}

func TestTwoWayBaselineBelongsToItsFile(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}, "y": {Command: "y"}})
	// The same CLI under another home: a file with a different set of servers.
	other := filepath.Join(t.TempDir(), "claude.json")
	data, _ := os.ReadFile(w.claude)
	_ = os.WriteFile(other, data, 0o600)
	w.claude = other
	w.editClaude(func(s map[string]any) { delete(s, "y") })
	w.reg = syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{
			SkillsDir: w.skillA,
			MCP:       adapter.MCPConfigSpec{Path: other, Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"},
		}},
		syncStub{id: "codex", t: adapter.ConfigTargets{
			SkillsDir: w.skillB,
			MCP:       adapter.MCPConfigSpec{Path: w.codex, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"},
		}},
	)

	w.sync(SyncOptions{})
	if _, ok := w.store()["y"]; !ok {
		t.Fatal("a file the baseline was not recorded for read as a deletion")
	}
	if lock, _ := LoadLock(w.l.LockPath()); len(lock.Baseline("claude", "mcp", other)) != 2 {
		t.Error("baseline not re-recorded for the new file")
	}
}

func TestTwoWayFailedPullIsNotPushedOrBaselined(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(setArgs("x", "2"))
	mcpDir := filepath.Dir(w.l.MCPFile())
	if err := os.Chmod(mcpDir, 0o555); err != nil {
		t.Fatal(err)
	}
	rep, err := w.l.Sync(context.Background(), SyncOptions{Registry: w.reg})
	_ = os.Chmod(mcpDir, 0o755)
	if err != nil || len(rep.Errs) == 0 {
		t.Fatalf("expected a pull-back error, got %v %v", err, rep.Errs)
	}
	if strings.Contains(w.codexText(), `args = ["2"]`) {
		t.Fatal("an edit the store could not save was pushed to codex")
	}

	w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"2"}) {
		t.Fatalf("after the failure the CLI edit was reverted: store args %q", got)
	}
}

func TestTwoWayEditToNothingRunnableIsIgnored(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}})
	w.editClaude(func(s map[string]any) { s["x"].(map[string]any)["command"] = "" })

	rep := w.sync(SyncOptions{})
	if got := w.store()["x"]; got.Command != "run" {
		t.Fatalf("store took an unrunnable edit: %+v", got)
	}
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "no command or url") }) {
		t.Errorf("ignored edit not reported: %q", rep.Notes)
	}
}

func TestTwoWayReinstalledCLIStartsWithoutBaseline(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}, "y": {Command: "y"}})
	codexOnly := syncRegistry(t, syncStub{id: "codex", t: adapter.ConfigTargets{
		SkillsDir: w.skillB,
		MCP:       adapter.MCPConfigSpec{Path: w.codex, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"},
	}})
	if _, err := w.l.Sync(context.Background(), SyncOptions{Registry: codexOnly}); err != nil {
		t.Fatal(err)
	}
	// Reinstalled with a config that holds only part of what it had.
	w.editClaude(func(s map[string]any) { delete(s, "y") })

	w.sync(SyncOptions{})
	if _, ok := w.store()["y"]; !ok {
		t.Fatal("a stale baseline from before the reinstall deleted y")
	}
}

func TestTwoWayDryRunMatchesRealRunWithAdoption(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(func(s map[string]any) { s["mine"] = map[string]any{"command": "mine"} })
	w.editClaude(setArgs("x", "2"))

	dry := w.sync(SyncOptions{DryRun: true})
	real := w.sync(SyncOptions{})
	norm := strings.NewReplacer("would be ", "", "would adopt from", "adopted from").Replace(strings.Join(dry.Lines, "\n"))
	if norm != stripBackups(real.Lines) {
		t.Errorf("dry run and real run disagree:\ndry:  %s\nreal: %s", norm, stripBackups(real.Lines))
	}
}

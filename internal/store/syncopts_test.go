// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestOneWaySyncDoesNotPullRulesFromThePrimary(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	primary := filepath.Join(t.TempDir(), "CLAUDE.md")
	if err := os.WriteFile(primary, []byte("# edited in claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.RulesFile(), []byte("# canonical\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "claude", installed: true,
		targets: adapter.ConfigTargets{RulesFile: primary, RulesStrategy: adapter.ManagedBlock}})
	if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg, OneWay: true}); err != nil {
		t.Fatal(err)
	}
	got, _ := l.CanonicalRules()
	if strings.Contains(got, "edited in claude") {
		t.Errorf("one-way sync pulled the primary's rules into the store: %q", got)
	}
}

func TestSyncNotesClaudeProjectScopeServersWithoutAdoptingThem(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), ".claude.json")
	body := `{"mcpServers":{},"projects":{"/a":{"mcpServers":{"x":{"command":"x"},"y":{"command":"y"}}},"/b":{"mcpServers":{"z":{"command":"z"}}}}}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "claude", installed: true,
		targets: adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"}}})
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "3 servers in Claude project scope aren't shared") {
		t.Errorf("notes = %q", rep.Notes)
	}
	defs, _ := l.LoadMCPDefs()
	if len(defs.Servers) != 0 {
		t.Errorf("project-scope servers were adopted: %v", defs.Servers)
	}
	for _, line := range rep.Lines {
		if strings.Contains(line, "project scope") {
			t.Errorf("a standing condition landed in Lines: %q", line)
		}
	}
}

func TestPruneBackupsKeepsNewestTenAndUntimestampedDirs(t *testing.T) {
	l := testLayout(t)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.Local)
	mk := func(name string) {
		if err := os.MkdirAll(filepath.Join(l.BackupsDir(), name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk("antigravity-gemini")
	var old []string
	for i := 0; i < 12; i++ {
		name := now.AddDate(0, 0, -60-i).Format("20060102-150405")
		mk(name)
		old = append(old, name)
	}
	recent := now.AddDate(0, 0, -5).Format("20060102-150405")
	mk(recent)
	l.pruneBackups(now)

	exists := func(n string) bool { _, err := os.Stat(filepath.Join(l.BackupsDir(), n)); return err == nil }
	if !exists("antigravity-gemini") || !exists(recent) {
		t.Error("pruned a dir it must keep")
	}
	kept := 0
	for _, n := range old {
		if exists(n) {
			kept++
		}
	}
	if kept != 9 {
		t.Errorf("kept %d old dirs, want 9 (newest 10 overall incl. the recent one)", kept)
	}
}

func TestSyncNotesMissingPrimaryRulesAndUnguardedCLIs(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	if err := os.MkdirAll(filepath.Dir(l.HookPolicyPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.HookPolicyPath(), []byte("[[rule]]\nid=\"r\"\ndecision=\"deny\"\nmatch=[\"rm -rf *\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{RulesFile: filepath.Join(t.TempDir(), "CLAUDE.md"),
			Hooks: adapter.HooksSpec{ConfigPath: filepath.Join(t.TempDir(), "settings.json"), Contract: adapter.HooksExitCode}}},
		fakeSyncAdapter{id: "opencode", installed: true},
		fakeSyncAdapter{id: "cursor", installed: true},
	)
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(rep.Notes, "\n")
	for _, want := range []string{"primary claude is missing", `[rules] primary = "<cli>" in ` + l.ManifestPath(), "guard policy not enforced in opencode, cursor (no pre-command hook)"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	if strings.Count(notes, "guard policy not enforced") != 1 {
		t.Errorf("guard note repeated:\n%s", notes)
	}
}

func TestBearerHeaderIsOmittedForALiteralTargetWithAnUnsetToken(t *testing.T) {
	t.Setenv("SWRM_UNSET_TOKEN", "")
	e := jsonServerEntry(MCPDef{URL: "https://x/mcp", Env: []string{"SWRM_UNSET_TOKEN"}})
	if e["headers"] != nil {
		t.Errorf("headers = %v, want none", e["headers"])
	}
}

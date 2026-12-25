// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

type fakeBinaryAdapter struct {
	adapter.Adapter
	id        string
	binary    string
	installed bool
	targets   adapter.ConfigTargets
}

func (f fakeBinaryAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: f.id, Binary: f.binary}
}

func (f fakeBinaryAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: f.installed}, nil
}

func (f fakeBinaryAdapter) ConfigTargets() adapter.ConfigTargets { return f.targets }

func TestMissingCommandsDoesNotBlockMCPOrSkills(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	dir := t.TempDir()
	skillsDir := filepath.Join(dir, "skills")
	cmdsDir := filepath.Join(dir, "commands")
	mcpPath := filepath.Join(dir, "claude.json")
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: skillsDir,
			Commands:  adapter.CommandsSpec{Dir: cmdsDir, Format: adapter.CommandsClaudeMD},
			MCP:       adapter.MCPConfigSpec{Path: mcpPath, Format: adapter.MCPClaudeCodeJSON, EnvVarSupport: true, ServersKey: "mcpServers"},
		}},
	)
	writeFile(t, l.MCPFile(), "[servers.srv1]\ncommand = \"echo\"\n")
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	writeFile(t, l.CommandPath("c1"), "---\ndescription: c\n---\nbody\n")
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg, SwrmBinary: "/usr/local/bin/swrm"}); err != nil || len(rep.Errs) > 0 {
		t.Fatalf("initial sync: err=%v errs=%v", err, rep.Errs)
	}
	if err := os.RemoveAll(l.CommandsDir()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, l.MCPFile(), "[servers.srv1]\ncommand = \"echo\"\n[servers.srv2]\ncommand = \"cat\"\n")
	writeFile(t, l.SkillPath("s2"), "---\nname: s2\ndescription: d\n---\nbody\n")

	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg, SwrmBinary: "/usr/local/bin/swrm"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) == 0 {
		t.Fatal("expected error for missing commands source")
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "s2")); err != nil {
		t.Errorf("expected s2 to be linked despite missing commands dir: %v", err)
	}
	mcpData, _ := os.ReadFile(mcpPath)
	if !strings.Contains(string(mcpData), "srv2") {
		t.Errorf("expected srv2 to be synced despite missing commands dir:\n%s", mcpData)
	}
}

func TestMissingMCPDoesNotBlockSkills(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	dir := t.TempDir()
	skillsDir := filepath.Join(dir, "skills")
	mcpPath := filepath.Join(dir, "claude.json")
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: skillsDir,
			MCP:       adapter.MCPConfigSpec{Path: mcpPath, Format: adapter.MCPClaudeCodeJSON, EnvVarSupport: true, ServersKey: "mcpServers"},
		}},
	)
	writeFile(t, l.MCPFile(), "[servers.srv1]\ncommand = \"echo\"\n")
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg, SwrmBinary: "/usr/local/bin/swrm"}); err != nil || len(rep.Errs) > 0 {
		t.Fatalf("initial sync: err=%v errs=%v", err, rep.Errs)
	}
	if err := os.Remove(l.MCPFile()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, l.SkillPath("s2"), "---\nname: s2\ndescription: d\n---\nbody\n")

	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg, SwrmBinary: "/usr/local/bin/swrm"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) == 0 {
		t.Fatal("expected error for missing mcp source")
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "s2")); err != nil {
		t.Errorf("expected s2 to be linked despite missing servers.toml: %v", err)
	}
}

func TestSharedSkillsDirFailureSkipsBaselineForAllSharers(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	shared := filepath.Join(t.TempDir(), "not-a-dir")
	writeFile(t, shared, "blocker")
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "cli1", installed: true, targets: adapter.ConfigTargets{SkillsDir: shared}},
		fakeSyncAdapter{id: "cli2", installed: true, targets: adapter.ConfigTargets{SkillsDir: shared}},
	)
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) != 1 {
		t.Fatalf("expected 1 error for shared dir failure, got %v", rep.Errs)
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("cli1", "skills", shared)) != 0 || len(lock.Baseline("cli2", "skills", shared)) != 0 {
		t.Errorf("expected no baseline recorded for either sharer on failure")
	}
}

func TestStoreSkillsDirRecordsNoBaseline(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "self", installed: true, targets: adapter.ConfigTargets{SkillsDir: l.SkillsDir()}},
	)
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("self", "skills", l.SkillsDir())) != 0 {
		t.Errorf("expected no baseline recorded for the store's own skills dir")
	}
	joined := strings.Join(rep.Notes, "\n")
	if !strings.Contains(joined, "store's own skills dir") {
		t.Errorf("expected note about store's own skills dir, got %v", rep.Notes)
	}
}

func TestForgetBaselinesKeepsCLIOnPathWhenDetectionFails(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	writeFile(t, l.SkillPath("s1"), "---\nname: s1\ndescription: d\n---\nbody\n")
	skillsDir := filepath.Join(t.TempDir(), "skills")
	reg1 := adapter.MustNewRegistry(
		fakeBinaryAdapter{id: "shcli", binary: "sh", installed: true, targets: adapter.ConfigTargets{SkillsDir: skillsDir}},
	)
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg1}); err != nil || len(rep.Errs) > 0 {
		t.Fatalf("initial sync: err=%v errs=%v", err, rep.Errs)
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("shcli", "skills", skillsDir)) == 0 {
		t.Fatal("expected baseline after initial sync")
	}
	reg2 := adapter.MustNewRegistry(
		fakeBinaryAdapter{id: "shcli", binary: "sh", installed: false, targets: adapter.ConfigTargets{SkillsDir: skillsDir}},
	)
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg2}); err != nil || len(rep.Errs) > 0 {
		t.Fatalf("timeout sync: err=%v errs=%v", err, rep.Errs)
	}
	lock, err = LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("shcli", "skills", skillsDir)) == 0 {
		t.Errorf("expected baseline to survive transient detection failure when binary is on PATH")
	}
}

func TestPullBackSharedSkillsDirUsesExistingSharerBaseline(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	shared := filepath.Join(t.TempDir(), "skills")
	writeFile(t, l.SkillPath("alpha"), "---\nname: alpha\ndescription: d\n---\nbody\n")
	writeFile(t, l.SkillPath("beta"), "---\nname: beta\ndescription: d\n---\nbody\n")
	regInitial := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "cliB", installed: true, targets: adapter.ConfigTargets{SkillsDir: shared}},
	)
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: regInitial}); err != nil || len(rep.Errs) > 0 {
		t.Fatalf("initial sync: err=%v errs=%v", err, rep.Errs)
	}
	// Delete alpha in the shared dir, then add cliA (no baseline yet) BEFORE cliB.
	if err := os.Remove(filepath.Join(shared, "alpha")); err != nil {
		t.Fatal(err)
	}
	regBoth := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "cliA", installed: true, targets: adapter.ConfigTargets{SkillsDir: shared}},
		fakeSyncAdapter{id: "cliB", installed: true, targets: adapter.ConfigTargets{SkillsDir: shared}},
	)
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: regBoth})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) > 0 {
		t.Fatalf("unexpected errs: %v", rep.Errs)
	}
	if _, err := os.Stat(l.SkillDir("alpha")); !os.IsNotExist(err) {
		t.Errorf("expected alpha deletion to be pulled back using cliB's baseline even though cliA came first")
	}
	if _, err := os.Lstat(filepath.Join(shared, "beta")); err != nil {
		t.Errorf("expected beta to stay linked: %v", err)
	}
}

type fakeHomeScopedAdapter struct {
	fakeSyncAdapter
}

func (f fakeHomeScopedAdapter) ForHome(home string) adapter.Adapter {
	t := f.targets
	t.RulesFile = filepath.Join(home, "AGENTS.md")
	return fakeSyncAdapter{id: f.id, installed: f.installed, targets: t}
}

func TestBuiltinSkillNoteDeduplicatesSharers(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	dir := t.TempDir()
	shared := filepath.Join(dir, "skills")
	builtinDir := filepath.Join(dir, "builtin")
	writeFile(t, filepath.Join(builtinDir, "skill-creator", "SKILL.md"), "---\nname: skill-creator\ndescription: d\n---\nbody\n")
	writeFile(t, l.SkillPath("skill-creator"), "---\nname: skill-creator\ndescription: d\n---\nbody\n")
	reg := adapter.MustNewRegistry(
		fakeHomeScopedAdapter{fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
			SkillsDir:        shared,
			BuiltinSkillsDir: builtinDir,
			RulesFile:        filepath.Join(dir, "default", "AGENTS.md"),
		}}},
	)
	homes := func() ([]ProfileHome, error) {
		return []ProfileHome{{CLI: "codex", Name: "work", Home: filepath.Join(dir, "work")}}, nil
	}
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg, Homes: homes})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(rep.Notes, "\n")
	if strings.Contains(joined, "codex, codex") {
		t.Errorf("expected deduplicated CLI IDs in builtin note, got %q", joined)
	}
	if !strings.Contains(joined, "is built into codex — not linked there") {
		t.Errorf("expected builtin note for codex, got %q", joined)
	}
}

func TestSyncDoesNotEmitStrayTableNoteWhenMCPWriteFails(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	codexDir := filepath.Join(t.TempDir(), "codex")
	cfg := filepath.Join(codexDir, "config.toml")
	// Managed block holds a stray table, and a colliding non-table outside breaks syncMCP write.
	writeFile(t, l.MCPFile(), "[servers.srv1]\ncommand = \"echo\"\n")
	writeFile(t, cfg, TOMLMarkers.Start+"\n[mcp_servers.old]\ncommand = \"cat\"\n\n[hook_trust]\nenabled = true\n"+TOMLMarkers.End+"\n")
	if err := os.Chmod(codexDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(codexDir, 0o755) })
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
			MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPTOMLTable, EnvVarSupport: true, ServersKey: "mcp_servers"},
		}},
	)
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory chmod")
	}
	if len(rep.Errs) == 0 {
		t.Fatalf("expected MCP write error on read-only dir")
	}
	joined := strings.Join(rep.Notes, "\n")
	if strings.Contains(joined, "sat inside swrm's managed block") {
		t.Errorf("expected no stray-table moved note when syncMCP failed, got %q", joined)
	}
}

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

func TestDryRunMCPDiffMasksLiteralSecrets(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"tavily": {Command: "npx", Env: []string{"TAVILY_API_KEY"}},
		"gadget": {URL: "https://x/mcp", Env: []string{"GADGET_TOKEN"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVILY_API_KEY", "tvly-SECRET")
	t.Setenv("GADGET_TOKEN", "tok-SECRET")
	target := filepath.Join(t.TempDir(), "mcp.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
	_, changed, diff, err := l.SyncMCP("cursor", spec, &Manifest{}, true)
	if err != nil || !changed {
		t.Fatalf("SyncMCP = %v, %v", changed, err)
	}
	if strings.Contains(diff, "SECRET") {
		t.Errorf("dry-run diff leaks a literal secret:\n%s", diff)
	}
	if !strings.Contains(diff, "TAVILY_API_KEY") || !strings.Contains(diff, "Bearer") {
		t.Errorf("diff lost the structure around the secrets:\n%s", diff)
	}
}

func TestDryRunSyncCreatesNothing(t *testing.T) {
	syncEnv(t)
	root := filepath.Join(t.TempDir(), "store")
	l := Layout{Root: root}
	skillsDir := filepath.Join(t.TempDir(), "cli", "skills")
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "codex", installed: true,
		targets: adapter.ConfigTargets{SkillsDir: skillsDir}})
	if _, err := l.Sync(context.Background(), SyncOptions{DryRun: true, Registry: reg}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{skillsDir, root, l.StateDir()} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("dry run created %s", p)
		}
	}
}

func TestExplicitSyncCreatesTheManifestThatOptsIntoAutoSync(t *testing.T) {
	syncEnv(t)
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "codex", installed: true,
		targets: adapter.ConfigTargets{SkillsDir: filepath.Join(t.TempDir(), "skills")}})
	m, err := LoadManifest(l.ManifestPath())
	if err != nil || l.AutoSync(m) {
		t.Fatalf("first run: AutoSync = %v, err = %v; want off", l.AutoSync(m), err)
	}
	if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil {
		t.Fatal(err)
	}
	m, err = LoadManifest(l.ManifestPath())
	if err != nil || !l.AutoSync(m) {
		t.Fatalf("after explicit sync: AutoSync = %v, err = %v; want on", l.AutoSync(m), err)
	}
}

// A Manage toggle saves a manifest on a store that never synced; only a real
// sync or an explicit `auto = true` lets later launches sync on their own.
func TestAManifestSavedByAToggleDoesNotOptIntoAutoSync(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "codex", installed: true,
		targets: adapter.ConfigTargets{SkillsDir: filepath.Join(t.TempDir(), "skills")}})
	m, err := LoadManifest(l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	m.Skills.Disabled = append(m.Skills.Disabled, "deploy")
	if err := m.Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	autoSync := func() bool {
		t.Helper()
		m, err := LoadManifest(l.ManifestPath())
		if err != nil {
			t.Fatal(err)
		}
		return l.AutoSync(m)
	}
	if autoSync() {
		t.Fatal("a toggle's manifest turned the startup sync on")
	}
	if _, err := l.Sync(context.Background(), SyncOptions{DryRun: true, Registry: reg}); err != nil {
		t.Fatal(err)
	}
	if autoSync() {
		t.Fatal("a dry run turned the startup sync on")
	}
	if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil {
		t.Fatal(err)
	}
	if !autoSync() {
		t.Fatal("a real sync did not turn the startup sync on")
	}

	fresh := testLayout(t)
	on := true
	if err := (&Manifest{Version: 1, Sync: SyncSettings{Auto: &on}}).Save(fresh.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	if m, err := LoadManifest(fresh.ManifestPath()); err != nil || !fresh.AutoSync(m) {
		t.Errorf("an explicit auto = true is off: %v", err)
	}
}

// An install that has synced but has no manifest keeps its auto-sync on; upgrading must not switch it off.
func TestAutoSyncStaysOnForInstallsThatHaveSynced(t *testing.T) {
	syncEnv(t)
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	if err := os.MkdirAll(l.StateDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.LockPath(), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(l.ManifestPath())
	if err != nil || !l.AutoSync(m) {
		t.Fatalf("synced install without a manifest: AutoSync = %v, err = %v; want on", l.AutoSync(m), err)
	}
}

func TestDryRunMCPDiffMasksSecretsWithQuotesAndBackslashes(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"tavily": {Command: "npx", Env: []string{"TAVILY_API_KEY", "SHORT"}},
		"gadget": {URL: "https://x/mcp", Env: []string{"GADGET_TOKEN"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVILY_API_KEY", `sec"ret\tail`)
	t.Setenv("GADGET_TOKEN", `tok"en\x`)
	t.Setenv("SHORT", "xy")
	target := filepath.Join(t.TempDir(), "mcp.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
	_, _, diff, err := l.SyncMCP("cursor", spec, &Manifest{}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{`sec"ret`, `sec\"ret`, `tok"en`, `tok\"en`, `ret\\tail`, `"xy"`} {
		if strings.Contains(diff, leak) {
			t.Errorf("diff leaks %q:\n%s", leak, diff)
		}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/process"

	"github.com/maxpill/swrm/internal/adapter"
)

type fakeSyncAdapter struct {
	adapter.Adapter
	id        string
	installed bool
	targets   adapter.ConfigTargets
}

func (f fakeSyncAdapter) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: f.id} }
func (f fakeSyncAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: f.installed}, nil
}
func (f fakeSyncAdapter) ConfigTargets() adapter.ConfigTargets { return f.targets }

func syncEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SWRM_HOME", filepath.Join(t.TempDir(), "swrm"))
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
}

func TestSyncSkipsPrimarySymlinkWhenPrimaryNotInstalled(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	dir := t.TempDir()
	primaryFile := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(primaryFile, []byte("# my rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	codexFile := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(primaryFile, codexFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.RulesFile(), []byte("# canonical\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "claude", installed: false, targets: adapter.ConfigTargets{
			RulesFile: primaryFile, RulesStrategy: adapter.ManagedBlock}},
		fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
			RulesFile: codexFile, RulesStrategy: adapter.ManagedBlock}},
	)
	if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(primaryFile)
	if strings.Contains(string(got), MarkdownMarkers.Start) {
		t.Errorf("sync wrote a managed block into the primary through a symlink:\n%s", got)
	}
}

type syncStub struct {
	id string
	t  adapter.ConfigTargets
}

func (s syncStub) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: s.id, DisplayName: s.id, Binary: s.id}
}

func (s syncStub) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true}, nil
}

func (s syncStub) Capabilities() adapter.Capabilities { return adapter.Capabilities{} }

func (s syncStub) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	return nil, adapter.ErrNotSupported
}

func (s syncStub) Preview(context.Context, adapter.Session, int) (string, error) {
	return "", adapter.ErrNotSupported
}

func (s syncStub) Transcript(context.Context, adapter.Session) (string, error) {
	return "", adapter.ErrNotSupported
}

func (s syncStub) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}

func (s syncStub) ResumeCommand(adapter.Session) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}

func (s syncStub) ResumeLatestCommand(string) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}

func (s syncStub) LaunchCommand(string, []string) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}

func (s syncStub) InitialPromptArgs(string) ([]string, error) { return nil, adapter.ErrNotSupported }

func (s syncStub) ConfigTargets() adapter.ConfigTargets { return s.t }

func (s syncStub) Descriptor() adapter.Descriptor { return adapter.Descriptor{} }

func (s syncStub) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}

func (s syncStub) Delete(context.Context, adapter.Session) error { return adapter.ErrNotSupported }

func (s syncStub) SessionFiles(adapter.Session) []string { return nil }

func syncRegistry(t *testing.T, stubs ...adapter.Adapter) adapter.Registry {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	r, err := adapter.NewRegistry(stubs...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSyncDryRunReportsRulesTheRealRunWouldPush(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	primary := filepath.Join(dir, "CLAUDE.md")
	codex := filepath.Join(dir, "codex.md")
	_ = os.WriteFile(primary, []byte("new rules\n"), 0o644)
	_ = os.WriteFile(codex, []byte("hand-written\n"), 0o644)
	reg := syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{RulesFile: primary, RulesStrategy: adapter.ManagedBlock}},
		syncStub{id: "codex", t: adapter.ConfigTargets{RulesFile: codex, RulesStrategy: adapter.ManagedBlock}},
	)

	dry, err := l.Sync(context.Background(), SyncOptions{DryRun: true, Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	real, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dry.Lines, "\n") != strings.Join(real.Lines, "\n") {
		t.Fatalf("dry-run lines differ from the real run:\ndry:  %q\nreal: %q", dry.Lines, real.Lines)
	}
	if again, _ := l.Sync(context.Background(), SyncOptions{Registry: reg}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

func TestSyncMCPAllDisabledReadsAsNothingMaterialized(t *testing.T) {
	l := testLayout(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{}}).Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	m, _ := LoadManifest(l.ManifestPath())
	spec := adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}
	payload, _, _, err := l.SyncMCP("cursor", adapter.ConfigTargets{MCP: spec}, m, false)
	if err != nil {
		t.Fatal(err)
	}
	if payload != CurrentMCPPayload(spec) {
		t.Fatalf("SyncMCP payload %q != CurrentMCPPayload %q: doctor would warn forever", payload, CurrentMCPPayload(spec))
	}
}

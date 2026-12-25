// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"slices"

	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
)

func codexSync(t *testing.T, l Layout, path string) (bool, error) {
	t.Helper()
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: path, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}}
	_, changed, _, err := l.SyncMCP("codex", targets, &Manifest{}, false)
	return changed, err
}

func TestCodexSyncRefusesAWriteThatWouldNotParse(t *testing.T) {
	l := testLayout(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{"b": {Command: "run"}}}).Save(l); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.toml")
	// mcp_servers is not a table, so the managed block's tables cannot exist.
	body := "mcp_servers = \"nope\"\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := codexSync(t, l, cfg); err == nil {
		t.Fatal("a write producing invalid TOML was not refused")
	}
	if got, _ := os.ReadFile(cfg); string(got) != body {
		t.Errorf("file changed: %q", got)
	}
}

func TestCodexSyncWritesNoEmptyBlockIntoAFileWithNone(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	existing := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(existing, []byte("model = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := codexSync(t, l, existing); err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got, _ := os.ReadFile(existing); string(got) != "model = \"x\"\n" {
		t.Errorf("file changed: %q", got)
	}
	missing := filepath.Join(dir, "new", "config.toml")
	if changed, err := codexSync(t, l, missing); err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("a file was created for an empty managed block")
	}
}

func TestCodexSyncStillEmptiesAnExistingBlock(t *testing.T) {
	l := testLayout(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{"b": {Command: "run"}}}).Save(l); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if _, err := codexSync(t, l, cfg); err != nil {
		t.Fatal(err)
	}
	if err := (&MCPDefs{Servers: map[string]MCPDef{}}).Save(l); err != nil {
		t.Fatal(err)
	}
	if changed, err := codexSync(t, l, cfg); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got, _ := os.ReadFile(cfg); strings.Contains(string(got), "mcp_servers.\"b\"") {
		t.Errorf("block not emptied: %s", got)
	}
}

func TestCodexTOMLStringsRoundTripControlCharacters(t *testing.T) {
	l := testLayout(t)
	args := []string{"\x1b[31m", "a\"b\\c", "tab\there\nline", "ünï ", "\x7f", "\a\v\f\r"}
	def := MCPDef{Command: "cmd\x1b", Args: args, URL: ""}
	if err := (&MCPDefs{Servers: map[string]MCPDef{"s": def}}).Save(l); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if _, err := codexSync(t, l, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(cfg)
	for _, bad := range []string{`\x`, `\a`, `\v`} {
		if strings.Contains(string(data), bad) {
			t.Errorf("TOML 1.0 has no %s escape:\n%s", bad, data)
		}
	}
	var doc struct {
		MCPServers map[string]MCPDef `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unparseable: %v\n%s", err, data)
	}
	got := doc.MCPServers["s"]
	if got.Command != def.Command || !slices.Equal(got.Args, args) {
		t.Errorf("round trip = %q %q", got.Command, got.Args)
	}
}

func TestCodexSyncLeavesInlineAndDottedServersForeign(t *testing.T) {
	for _, body := range []string{
		"[mcp_servers]\nfoo = { command = \"x\" }\n",
		"mcp_servers.foo.command = \"x\"\n",
	} {
		l := testLayout(t)
		if err := (&MCPDefs{Servers: map[string]MCPDef{"foo": {Command: "x"}}}).Save(l); err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := codexSync(t, l, cfg); err != nil {
			t.Errorf("%q: %v", body, err)
		}
		got, _ := os.ReadFile(cfg)
		var probe map[string]any
		if err := toml.Unmarshal(got, &probe); err != nil {
			t.Errorf("%q: result does not parse: %v\n%s", body, err, got)
		}
	}
}

// One server whose env_vars uses a table form swrm does not decode must not
// stop pull-back or discovery for the others.
func TestCodexTableFormEnvVarsOnlyAffectsThatServer(t *testing.T) {
	l := testLayout(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{"b": {Command: "run"}}}).Save(l); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if _, err := codexSync(t, l, cfg); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n[mcp_servers.remote]\ncommand = \"r\"\nenv_vars = [{ name = \"X\", source = \"remote\" }]\n\n[mcp_servers.plain]\ncommand = \"p\"\n")
	_ = f.Close()
	spec := adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}

	owned, foreign, _, ok := l.managedMCP(spec)
	if !ok || owned["b"].Command != "run" || !foreign["remote"] || !foreign["plain"] {
		t.Fatalf("ok=%v owned=%v foreign=%v", ok, owned, foreign)
	}
	var skipped, adopted []string
	for _, it := range l.Discover("codex", adapter.ConfigTargets{MCP: spec}) {
		if it.Skip != "" {
			skipped = append(skipped, it.Name)
		} else {
			adopted = append(adopted, it.Name)
		}
	}
	if !slices.Equal(adopted, []string{"plain"}) || !slices.Equal(skipped, []string{"remote"}) {
		t.Errorf("adopted %v skipped %v", adopted, skipped)
	}
}

// Codex appends a new table after the last one, inside swrm's block when the block ends the file.
// Such a table is moved out, never dropped.
func TestCodexTableInsideTheManagedBlockIsMovedOutNotDropped(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}})
	trust := "[hooks.state.\"/h/hooks.json:pre_tool_use:0:0\"]\ntrusted_hash = \"sha256:abc\"\n"
	w.editCodex(TOMLMarkers.End, trust+TOMLMarkers.End)

	dry := w.sync(SyncOptions{DryRun: true})
	rep := w.sync(SyncOptions{})
	text := w.codexText()
	end := strings.Index(text, TOMLMarkers.End)
	if at := strings.Index(text, trust); at < end {
		t.Fatalf("trust table lost or still inside the block:\n%s", text)
	}
	if block, _ := ExtractBlock(text, TOMLMarkers); !strings.Contains(block, `mcp_servers."x"`) || strings.Contains(block, "hooks.state") {
		t.Errorf("block = %q", block)
	}
	for _, r := range []SyncReport{dry, rep} {
		if !hasLine(r.Notes, "hooks.state", "managed block") {
			t.Errorf("no note for the moved table:\n%s", strings.Join(r.Notes, "\n"))
		}
	}
	if again := w.sync(SyncOptions{}); again.Changed() || hasLine(again.Notes, "hooks.state") {
		t.Fatalf("second sync: lines %q notes %q", again.Lines, again.Notes)
	}
	if w.codexText() != text {
		t.Fatalf("second sync rewrote config.toml:\n%s", w.codexText())
	}
}

func TestTOMLStrayTablesKeepsServerSubTablesInside(t *testing.T) {
	block := "[mcp_servers.x]\ncommand = \"a\"\n[mcp_servers.x.env]\nK = \"$K\"\n\n[hooks.state.\"h\"]\ntrusted_hash = \"1\"\n\n[[profiles]]\nname = \"p\"\n"
	got := tomlStrayTables(block, "mcp_servers")
	want := []string{"[hooks.state.\"h\"]\ntrusted_hash = \"1\"", "[[profiles]]\nname = \"p\""}
	if !slices.Equal(got, want) {
		t.Fatalf("stray = %q, want %q", got, want)
	}
}

func TestRemoveTOMLTableKeepsNeighbourComments(t *testing.T) {
	in := "[mcp_servers.foo]\ncommand = \"x\"\n\n# notes about bar\n[mcp_servers.bar]\ncommand = \"y\"\n"
	want := "\n# notes about bar\n[mcp_servers.bar]\ncommand = \"y\"\n"
	if got := removeTOMLTable(in, "mcp_servers", "foo"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	tail := "[mcp_servers.foo]\ncommand = \"x\"\n# keep me\n"
	if got := removeTOMLTable(tail, "mcp_servers", "foo"); !strings.Contains(got, "# keep me") {
		t.Errorf("trailing comment lost: %q", got)
	}
}

func TestSyncReportsEmptyCodexBlockAndForgetsLock(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	_ = os.WriteFile(cfg, []byte("model = \"x\"\n"), 0o644)
	reg := syncRegistry(t, syncStub{id: "codex", t: adapter.ConfigTargets{
		MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"},
	}})

	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(cfg)
	if string(data) != "model = \"x\"\n" && !rep.Changed() {
		t.Fatalf("config.toml rewritten but sync reported no change:\n%s", data)
	}
	lock, _ := LoadLock(l.LockPath())
	if _, ok := lock.Find("codex", "mcp", cfg); ok {
		t.Error("lock records an mcp payload although nothing is materialized")
	}
}

func TestOwnedCodexBlockWithEnvTableIsKept(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}, "y": {Command: "go"}})
	w.editCodex(`command = "run"`, "command = \"run\"\nenv = { KEY = \"lit\" }")

	rep := w.sync(SyncOptions{})
	if !strings.Contains(w.codexText(), `env = { KEY = "lit" }`) {
		t.Fatalf("env table lost:\n%s", w.codexText())
	}
	if got := w.store()["x"]; len(got.Env) != 0 {
		t.Fatalf("literal env pulled into the store: %+v", got)
	}
	if !hasNote(rep, "codex", "x", "can't model") {
		t.Errorf("no note: %q", rep.Notes)
	}
	if again := w.sync(SyncOptions{}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

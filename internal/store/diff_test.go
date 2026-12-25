// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A dry run must show the change it would make — a real unified diff, not a
// one-line "would touch this file" — and a real run must not pay for one.
func TestDryRunCarriesAUnifiedDiff(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	l := Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(l.RulesFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.RulesFile(), []byte("Always use uv.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(t.TempDir(), "AGENTS.md")
	if err := os.WriteFile(target, []byte("# My own notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := adapter.ConfigTargets{RulesFile: target, RulesStrategy: adapter.ManagedBlock}

	_, changed, diff, err := l.SyncRules("codex", targets, true)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("dry run did not see the pending change")
	}
	for _, want := range []string{"--- " + target, "+Always use uv.", " # My own notes"} {
		if !strings.Contains(diff, want) {
			t.Errorf("diff missing %q:\n%s", want, diff)
		}
	}
	if strings.Contains(diff, "-# My own notes") {
		t.Errorf("diff claims the user's own content would be removed:\n%s", diff)
	}
	if data, _ := os.ReadFile(target); string(data) != "# My own notes\n" {
		t.Fatal("dry run wrote to the target")
	}

	// The real write carries no diff and changes the file.
	_, changed, diff, err = l.SyncRules("codex", targets, false)
	if err != nil || !changed {
		t.Fatalf("real sync: changed=%v err=%v", changed, err)
	}
	if diff != "" {
		t.Error("a real sync computed a diff it has no reader for")
	}

	// Once in sync, a dry run is silent.
	_, changed, diff, _ = l.SyncRules("codex", targets, true)
	if changed || diff != "" {
		t.Errorf("in-sync dry run reported changed=%v diff=%q", changed, diff)
	}
}

func TestDryRunDiffForMCPJSON(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	l := Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"tavily": {Command: "npx", Args: []string{"-y", "tavily-mcp"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "mcp.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: path, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}

	_, changed, diff, err := l.SyncMCP("claude", spec, &Manifest{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !strings.Contains(diff, `+      "command": "npx"`) {
		t.Errorf("changed=%v, diff:\n%s", changed, diff)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("dry run created the target file")
	}
}

func TestWriteFileAtomicKeepsSymlinkAndPrivateMode(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "opencode.json")
	_ = os.MkdirAll(filepath.Dir(real), 0o755)
	_ = os.WriteFile(real, []byte("{}"), 0o600)
	link := filepath.Join(dir, "opencode.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(link, []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("symlinked target was replaced by a regular file")
	}
	st, _ := os.Stat(real)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want the existing 0600 kept", st.Mode().Perm())
	}
	if data, _ := os.ReadFile(real); string(data) != `{"a":1}` {
		t.Errorf("content not written through the link: %s", data)
	}
}

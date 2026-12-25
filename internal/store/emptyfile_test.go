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

func TestEmptyVendorJSONIsAnEmptyDocument(t *testing.T) {
	for _, content := range []string{"", "  \n\t\n"} {
		l := testLayout(t)
		defs := &MCPDefs{Servers: map[string]MCPDef{"s": {Command: "npx"}}}
		if err := defs.Save(l); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "mcp.json")
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
		if _, changed, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil || !changed {
			t.Fatalf("content %q: SyncMCP = %v, %v; want written", content, changed, err)
		}
	}
}

func TestOpenCodeJSONWithCommentsGivesOneClearError(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{"s": {Command: "npx"}}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(target, []byte("{\n // mine\n \"mcp\": {},\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPOpenCodeJSON, ServersKey: "mcp"}}
	_, _, _, err := l.SyncMCP("opencode", spec, &Manifest{}, false)
	if err == nil || !strings.Contains(err.Error(), "has comments or trailing commas; swrm won't rewrite it") {
		t.Fatalf("err = %v", err)
	}
}

func TestEmptyVendorJSONReadersSeeNoServers(t *testing.T) {
	target := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	spec := adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}
	if names, err := testLayout(t).ForeignMCPNames(spec); err != nil || len(names) != 0 {
		t.Errorf("ForeignMCPNames = %v, %v; want none and no error", names, err)
	}
	if _, _, _, ok := testLayout(t).managedMCP(spec); !ok {
		t.Error("managedMCP read an empty file as unknown")
	}
}

func TestDecodeJSONNullIsEmptyDocument(t *testing.T) {
	var doc map[string]any
	if err := decodeJSON([]byte("null\n"), &doc); err != nil {
		t.Fatal(err)
	}
	doc["k"] = 1
}

func TestSyncMCPNullClaudeJSONDoesNotPanic(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "claude.json")
	if err := os.WriteFile(target, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPClaudeCodeJSON, EnvVarSupport: true, ServersKey: "mcpServers",
	}}
	if _, _, _, err := l.SyncMCP("claude", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, target); !strings.Contains(got, "mcpServers") {
		t.Errorf("not a valid object: %s", got)
	}
}

func TestClaudeSettingsParityNullProfileFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	_ = os.WriteFile(src, []byte(primarySettings), 0o600)
	_ = os.WriteFile(dst, []byte("null"), 0o600)
	if _, err := ClaudeSettingsParity(src, dst); err != nil {
		t.Fatal(err)
	}
	if readSettings(t, dst)["theme"] != "dark" {
		t.Error("keys not filled")
	}
}

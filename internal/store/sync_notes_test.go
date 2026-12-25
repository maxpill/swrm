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

// An edit to a plugin's MCP server cannot reach the store; sync overwrites it
// and says so.
func TestEditedPluginMCPServerIsANote(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	path := filepath.Join(f.oc, "opencode.json")
	data := read(t, path)
	edited := strings.Replace(data, `"--x"`, `"--x", "--mine"`, 1)
	if edited == data {
		t.Fatalf("fixture changed:\n%s", data)
	}
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := f.sync(SyncOptions{})
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "pmcp") {
		t.Errorf("no note about the discarded edit:\n%s", strings.Join(rep.Notes, "\n"))
	}
	if strings.Contains(read(t, path), "--mine") {
		t.Error("edit was kept")
	}
}

// An agy server using the legacy serverUrl key is reported, not ignored.
func TestLegacyServerURLIsReported(t *testing.T) {
	l := testLayout(t)
	path := filepath.Join(t.TempDir(), "mcp_config.json")
	writeFile(t, path, `{"mcpServers":{"old":{"serverUrl":"https://x.example/mcp"}}}`)
	spec := adapter.MCPConfigSpec{Path: path, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}
	var skip string
	for _, it := range l.Discover("antigravity", adapter.ConfigTargets{MCP: spec}) {
		if it.Name == "old" {
			skip = it.Skip
		}
	}
	if !strings.Contains(skip, "serverUrl") {
		t.Errorf("skip = %q", skip)
	}
}

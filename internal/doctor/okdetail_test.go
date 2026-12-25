// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

func jsonTargetWithTavily(t *testing.T) (store.Layout, adapter.ConfigTargets, string) {
	t.Helper()
	l := doctorLayout(t)
	defs := &store.MCPDefs{}
	if err := defs.Set("tavily", store.MCPDef{Command: "npx"}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(target, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return l, adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}, target
}

func TestMCPCheckOKWhenNoServersOwned(t *testing.T) {
	l, targets, target := jsonTargetWithTavily(t)
	m := &store.Manifest{MCP: store.SectionToggles{Disabled: []string{"tavily"}}}
	lock := &store.Lock{}
	lock.Record("claude", "mcp", target, "{}")
	got := mcpCheck(l, lock, targetsStub{id: "claude", t: targets}, store.PluginContents{}, m)
	// Nothing to own is nothing wrong: either a clean row or a skip, never a warning.
	if got.Status != OK && got.Status != Skip {
		t.Fatalf("no owned servers reported %v: %s", got.Status, got.Detail)
	}
}

func TestOKChecksCarryDetail(t *testing.T) {
	if c := driftCheck(&store.Lock{}, "claude", "rules", "", "x", "x", true); c.Status != OK || c.Detail == "" {
		t.Errorf("driftCheck OK needs detail: %+v", c)
	}
	l, targets, _ := jsonTargetWithTavily(t)
	if c := mcpCollisionCheck(l, "claude", targets); c.Status != OK || c.Detail == "" {
		t.Errorf("mcp names OK needs detail: %+v", c)
	}
	for _, c := range toolChecks() {
		if c.Status == OK && c.Detail == "" {
			t.Errorf("%s OK without detail", c.Name)
		}
	}
}

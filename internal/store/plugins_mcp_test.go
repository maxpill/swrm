// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func ocServers(t *testing.T, f *itemsFixture) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(read(t, filepath.Join(f.oc, "opencode.json"))), &doc); err != nil {
		t.Fatal(err)
	}
	servers, _ := doc["mcp"].(map[string]any)
	return servers
}

// Plugin servers are swrm's own entries: the baseline must hold them, or they are read as the user's copies and adopted.
func TestPluginMCPServerNeverEntersTheStore(t *testing.T) {
	for _, off := range []string{"disabled", "uninstalled"} {
		t.Run(off, func(t *testing.T) {
			f := newItemsFixture(t)
			if err := (&MCPDefs{Servers: map[string]MCPDef{"mine": {Command: "mine"}}}).Save(f.l); err != nil {
				t.Fatal(err)
			}
			f.sync(SyncOptions{})
			before := read(t, f.l.MCPFile())
			rep := f.sync(SyncOptions{})
			if after := read(t, f.l.MCPFile()); after != before {
				t.Fatalf("second sync changed servers.toml:\n%s\nlines: %q", after, rep.Lines)
			}
			if _, ok := ocServers(t, f)["pmcp"]; !ok {
				t.Fatal("plugin server not materialized")
			}

			if off == "disabled" {
				disablePlugin(t, f.l, "kit")
			} else {
				f.reg = adapter.MustNewRegistry(withoutPlugins(f.reg)...)
			}
			f.sync(SyncOptions{})
			if after := read(t, f.l.MCPFile()); after != before {
				t.Fatalf("plugin %s: servers.toml changed:\n%s", off, after)
			}
			if _, ok := ocServers(t, f)["pmcp"]; ok {
				t.Fatalf("plugin %s: its server is still in opencode", off)
			}
			if _, ok := ocServers(t, f)["mine"]; !ok {
				t.Fatalf("plugin %s: the store's server left opencode", off)
			}
		})
	}
}

// withoutPlugins is the registry with every plugin source emptied.
func withoutPlugins(reg adapter.Registry) []adapter.Adapter {
	var out []adapter.Adapter
	for _, a := range reg.All() {
		if p, ok := a.(pluginSyncAdapter); ok {
			p.plugins = nil
			a = p
		}
		out = append(out, a)
	}
	return out
}

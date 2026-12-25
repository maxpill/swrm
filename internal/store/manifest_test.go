// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A misspelled one_way loaded as nothing, which is two-way sync.
func TestManifestWithAnUnknownKeyIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.toml")
	for body, key := range map[string]string{
		"version = 1\n[sync]\none_wya = true\n":       "sync.one_wya",
		"version = 1\n[skill]\ndisabled = [\"x\"]\n":  "skill",
		"[skills]\ndisable = [\"x\"]\n":               "skills.disable",
		"version = 1\none_way = true\n":               "one_way",
		"[rules]\nprimary = \"codex\"\nsecond = \"\"": "rules.second",
	} {
		writeFile(t, path, body)
		if _, err := LoadManifest(path); err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: err = %v, want it to name %s and the file", body, err, key)
		}
	}
}

func TestSyncStopsOnAManifestItCannotTrust(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}})
	writeFile(t, w.l.ManifestPath(), "[sync]\none_wya = true\n")
	if _, err := w.l.Sync(context.Background(), SyncOptions{Registry: w.reg}); err == nil || !strings.Contains(err.Error(), "one_wya") {
		t.Errorf("err = %v", err)
	}
}

func TestEveryManifestSwrmWritesLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.toml")
	off := false
	toggles := SectionToggles{Disabled: []string{"a", "codex:b"}}
	for _, m := range []Manifest{
		{},
		{Version: 1},
		{Version: 1, Skills: toggles, MCP: toggles, Commands: toggles, Agents: toggles, Plugins: toggles,
			Sync: SyncSettings{Auto: &off, OneWay: true, Adopt: true}, Rules: RulesSettings{Primary: "codex"}},
	} {
		if err := m.Save(path); err != nil {
			t.Fatal(err)
		}
		got, err := LoadManifest(path)
		if err != nil {
			t.Fatalf("%v\n%s", err, read(t, path))
		}
		m.Exists = true
		if !reflect.DeepEqual(*got, m) {
			t.Errorf("got %+v, want %+v", *got, m)
		}
	}
	// A manifest in the older layout, without commands, agents or plugin sections, must still load.
	writeFile(t, path, "version = 1\n\n[skills]\ndisabled = []\n\n[mcp]\ndisabled = [\"x\"]\n\n[sync]\nauto = true\nadopt = false\n\n[rules]\nprimary = \"\"\n")
	if _, err := LoadManifest(path); err != nil {
		t.Error(err)
	}
}

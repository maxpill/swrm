// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestPluginsListsEnabledUserScopePlugins(t *testing.T) {
	home := t.TempDir()
	root := func(name string) string {
		dir := filepath.Join(home, "plugins", "cache", "mkt", name, "1.0.0")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	on, off, project := root("on"), root("off"), root("project")
	installed := `{"version":2,"plugins":{
		"on@mkt":[{"scope":"user","installPath":"` + on + `"}],
		"off@mkt":[{"scope":"user","installPath":"` + off + `"}],
		"project@mkt":[{"scope":"project","installPath":"` + project + `"}],
		"gone@mkt":[{"scope":"user","installPath":"` + filepath.Join(home, "missing") + `"}]}}`
	if err := os.WriteFile(filepath.Join(home, "plugins", "installed_plugins.json"), []byte(installed), 0o644); err != nil {
		t.Fatal(err)
	}
	settings := `{"enabledPlugins":{"on@mkt":true,"off@mkt":false,"project@mkt":true,"gone@mkt":true}}`
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (&Adapter{Home: home}).Plugins()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (adapter.Plugin{Name: "on", Root: on}) {
		t.Errorf("Plugins() = %+v", got)
	}
	if got, err := (&Adapter{Home: t.TempDir()}).Plugins(); err != nil || got != nil {
		t.Errorf("a home without plugins gave %v, %v", got, err)
	}
}

// Map order must not decide which of two same-named plugins is shared, or the
// link flips between them from one sync to the next.
func TestPluginsOrderIsStableForOneNameFromTwoMarketplaces(t *testing.T) {
	home := t.TempDir()
	a, b := filepath.Join(home, "a", "kit"), filepath.Join(home, "b", "kit")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	installed := `{"plugins":{"kit@b":[{"scope":"user","installPath":"` + b + `"}],"kit@a":[{"scope":"user","installPath":"` + a + `"}]}}`
	if err := os.WriteFile(filepath.Join(home, "plugins", "installed_plugins.json"), []byte(installed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"enabledPlugins":{"kit@a":true,"kit@b":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		got, err := (&Adapter{Home: home}).Plugins()
		if err != nil || len(got) != 2 || got[0].Root != a {
			t.Fatalf("Plugins() = %+v, %v", got, err)
		}
	}
}

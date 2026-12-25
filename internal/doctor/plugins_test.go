// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

// Everything materialized from a plugin points through store/plugins/<name>;
// a link that is missing, dangling or behind the install breaks all of it.
func TestPluginsCheckWarnsOnABrokenStoreLink(t *testing.T) {
	l := doctorLayout(t)
	root := t.TempDir()
	pc := store.PluginContents{Plugins: []adapter.Plugin{{Name: "tools", Root: root}}}
	check := func() Check { return pluginsCheck(l, pc, &store.Manifest{}, nil) }

	if got := check(); got.Status != Warn || got.Treatment != TreatmentSync || !strings.Contains(got.Detail, "tools") {
		t.Errorf("unlinked: %+v", got)
	}
	if err := os.MkdirAll(l.PluginsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "old-version"), l.PluginLink("tools")); err != nil {
		t.Fatal(err)
	}
	if got := check(); got.Status != Warn || got.Treatment != TreatmentSync {
		t.Errorf("dangling: %+v", got)
	}

	v2 := filepath.Join(root, "v2")
	if err := os.Mkdir(v2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(l.PluginLink("tools")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, l.PluginLink("tools")); err != nil {
		t.Fatal(err)
	}
	if got := check(); got.Status != OK {
		t.Errorf("linked: %+v", got)
	}
	pc.Plugins[0].Root = v2
	if got := check(); got.Status != Warn || got.Treatment != TreatmentSync {
		t.Errorf("link behind the install: %+v", got)
	}

	pc.Plugins[0].Root = filepath.Join(root, "uninstalled")
	if got := check(); got.Status != Warn || got.Treatment != TreatmentNone || !strings.Contains(got.Detail, "reinstall") {
		t.Errorf("install dir gone, which sync cannot fix: %+v", got)
	}
}

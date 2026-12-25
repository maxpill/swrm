// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A sync that cannot read variants.toml must not drop the profile homes' baselines.
func TestUnreadableVariantsKeepProfileBaselines(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.sync()
	work := f.homes[0].Home
	editServers(t, work, func(s map[string]any) { delete(s, "c") })

	f.homeErr = errors.New("variants.toml: bad")
	f.sync()
	f.homeErr = nil
	rep := f.sync()

	if _, back := claudeServers(t, work)["c"]; back {
		t.Errorf("deletion in claude@work reverted after one unreadable variants.toml; lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
	defs, _ := f.l.LoadMCPDefs()
	if _, ok := defs.Servers["c"]; ok {
		t.Error("server deleted in claude@work is still in the store")
	}
}

type flakyPluginSource struct {
	pluginSyncAdapter
	fail *bool
}

func (p flakyPluginSource) Plugins() ([]adapter.Plugin, error) {
	if *p.fail {
		return nil, errors.New("settings.json: invalid character '}'")
	}
	return p.plugins, nil
}

// A plugin list that cannot be read is unknown, not empty: nothing a plugin supplied is removed.
func TestUnreadablePluginSourceKeepsPluginItems(t *testing.T) {
	f := newItemsFixture(t)
	fail := false
	f.reg = adapter.MustNewRegistry(
		flakyPluginSource{pluginSyncAdapter: pluginSyncAdapter{
			fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
				SkillsDir: filepath.Join(f.claude, "skills"),
			}},
			plugins: []adapter.Plugin{{Name: "kit", Root: f.plugin}},
		}, fail: &fail},
		fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: f.agentsHome,
			Agents:    adapter.AgentsSpec{Dir: filepath.Join(f.codex, "agents"), Format: adapter.AgentsCodexTOML},
		}},
	)
	f.sync(SyncOptions{})
	if _, err := os.Lstat(filepath.Join(f.agentsHome, "pskill")); err != nil {
		t.Fatalf("plugin skill not linked into codex to begin with: %v", err)
	}
	fail = true
	rep := f.sync(SyncOptions{})
	if _, err := os.Lstat(filepath.Join(f.agentsHome, "pskill")); err != nil {
		t.Errorf("one unreadable plugin source unlinked the plugin skill from codex; lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if _, err := os.Lstat(filepath.Join(f.codex, "agents", "pagent.toml")); err != nil {
		t.Errorf("plugin agent removed from codex: %v", err)
	}
}

// A hand-edited rules block whose backup fails is left as it is.
func TestRulesHandEditKeptWhenItsBackupFails(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.sync()
	path := filepath.Join(f.homes[0].Home, "CLAUDE.md")
	data, _ := os.ReadFile(path)
	edited := strings.Replace(string(data), "# rules", "# rules\nmy own line", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.l.BackupsDir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.l.BackupsDir(), 0o700) })
	rep, err := f.l.Sync(context.Background(), SyncOptions{
		Registry: f.reg, SwrmBinary: "/usr/local/bin/swrm",
		Homes: func() ([]ProfileHome, error) { return f.homes, nil },
	})
	t.Logf("err=%v errs=%v", err, rep.Errs)
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "my own line") {
		t.Errorf("hand edit overwritten although its backup failed:\n%s", got)
	}
}

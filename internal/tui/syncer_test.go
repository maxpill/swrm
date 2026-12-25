// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/store"
)

// syncFixture is a home with claude installed and one store skill it lacks.
func syncFixture(t *testing.T, manifest string) (store.Layout, adapter.Registry) {
	t.Helper()
	home := hermeticHome(t)
	bin := t.TempDir()
	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "claude"), "#!/bin/sh\necho 1.0\n")
	t.Setenv("PATH", bin)
	t.Setenv("SWRM_BIN", "/opt/swrm")
	l := store.Default()
	if manifest != "" {
		write(l.ManifestPath(), manifest)
	}
	write(l.SkillPath("deploy"), "---\nname: deploy\ndescription: d\n---\nbody\n")
	write(filepath.Join(home, ".claude", "CLAUDE.md"), "# rules\n")
	return l, adapter.MustNewRegistry(claude.New())
}

// deliver runs cmd and hands every message it yields back to update.
func deliver(update func(tea.Msg) tea.Cmd, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if cmds, ok := cmdList(msg); ok {
		for _, c := range cmds {
			deliver(update, c)
		}
		return
	}
	switch msg.(type) {
	case syncDoneMsg, manageLoadedMsg, homeSyncedMsg:
		deliver(update, update(msg))
	}
}

func deliverManage(m *manageScreen, cmd tea.Cmd) {
	deliver(func(msg tea.Msg) tea.Cmd { _, next := m.Update(msg); return next }, cmd)
}

func claudeHasDeploy() bool {
	_, err := os.Stat(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "skills", "deploy"))
	return err == nil
}

// Manage edits sync to the CLIs only after the user opts in.
func TestManageEditsSyncOnlyAfterTheOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, manifest string
		want           bool
	}{{"never synced", "", false}, {"auto off", "[sync]\nauto = false\n", false}, {"auto on", "[sync]\nauto = true\n", true}} {
		for what, msg := range map[string]tea.Msg{"form": manageMutatedMsg{what: "added x"}, "editor": editorFinishedMsg{}, "toggle": keyMsg(" ")} {
			t.Run(tc.name+" "+what, func(t *testing.T) {
				_, reg := syncFixture(t, tc.manifest)
				m := newManageScreen(NewTheme())
				m.registry, m.tab = reg, tabSkills
				m.items[tabSkills] = []manageItem{{name: "other", enabled: true}}
				_, cmd := m.Update(msg)
				deliverManage(m, cmd)
				if got := claudeHasDeploy(); got != tc.want {
					t.Errorf("reached claude = %v, want %v (err %q)", got, tc.want, m.err)
				}
				if m.syncing {
					t.Error("still syncing")
				}
				if !tc.want && !strings.Contains(m.Status(), "press s") {
					t.Errorf("status does not say how to share it: %q", m.Status())
				}
			})
		}
	}
}

func TestManageSyncKeyIsExplicit(t *testing.T) {
	_, reg := syncFixture(t, "[sync]\nauto = false\n")
	m := newManageScreen(NewTheme())
	m.registry, m.tab = reg, tabSkills
	_, cmd := m.Update(keyMsg("s"))
	deliverManage(m, cmd)
	if !claudeHasDeploy() {
		t.Error("s did not sync")
	}
}

// The header stays pending while a one-way sync still holds items back.
func TestApplyKeepsTheHeaderPendingWhileItemsWait(t *testing.T) {
	_, reg := syncFixture(t, "[sync]\none_way = true\n")
	mine := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "skills", "local", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("---\nname: local\ndescription: d\n---\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := applySyncPlanCmd(reg, nil)()
	r := newTestRoot(t)
	r.Update(done)
	if r.syncState != syncPending {
		t.Errorf("syncState = %v (%q), want pending", r.syncState, r.syncGlyph())
	}
	if m := r.screens[ScreenManage].(*manageScreen); len(m.pending) != 1 {
		t.Errorf("manage pending = %v, want the skill that waits", m.pending)
	}
}

func TestManageKeepsAnEditorErrorAfterItsReload(t *testing.T) {
	syncFixture(t, "")
	m := newManageScreen(NewTheme())
	m.tab = tabSkills
	_, cmd := m.Update(editorFinishedMsg{err: errors.New("nvim: exit status 1")})
	deliverManage(m, cmd)
	if !strings.Contains(m.Status(), "nvim") {
		t.Errorf("the editor's error is gone: %q", m.Status())
	}
}

// A chat opened in a new tab while the startup sync runs starts on its result.
func TestTabLaunchWaitsForTheStartupSync(t *testing.T) {
	var b bgSync
	b.begin()
	launched := make(chan struct{})
	cmd := b.settled(b.track(func() tea.Msg { close(launched); return nil }))
	go cmd()
	select {
	case <-launched:
		t.Fatal("launched under a running sync")
	case <-time.After(100 * time.Millisecond):
	}
	b.end()
	select {
	case <-launched:
	case <-time.After(2 * time.Second):
		t.Fatal("never launched")
	}
}

func TestTabLaunchSyncsFirst(t *testing.T) {
	var order []string
	b := bgSync{fresh: func(func(string)) { order = append(order, "sync") }}
	b.settled(b.track(func() tea.Msg { order = append(order, "launch"); return nil }))()
	if strings.Join(order, " ") != "sync launch" {
		t.Errorf("order = %v", order)
	}
}

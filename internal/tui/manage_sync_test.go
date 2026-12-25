// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/store"
)

func TestSyncErrorsKeepTheReportAndMarkTheSyncFailed(t *testing.T) {
	m := newTestManage(t)
	m.Update(syncDoneMsg{lines: []string{"wrote x", "! boom"}, err: errors.New("boom")})
	if len(m.syncLog) != 2 || m.syncLog[1] != "! boom" {
		t.Errorf("the report lines were dropped: %q", m.syncLog)
	}
}

func TestPostEditSyncMarksManageSyncing(t *testing.T) {
	m := newTestManage(t)
	m.Update(manageMutatedMsg{what: "rule x"})
	if !m.syncing {
		t.Error("the post-edit sync runs without syncing set")
	}
}

func TestAutoSyncDoneReloadsManageWhileAway(t *testing.T) {
	r := newTestRoot(t)
	_, cmd := r.Update(autoSyncDoneMsg{})
	if cmd == nil {
		t.Fatal("Manage set loading=true but its load command was dropped; it would stay on loading forever")
	}
}

func TestManageSyncKeysIgnoredWhileSyncing(t *testing.T) {
	m := newTestManage(t)
	m.pending = []store.Adoptable{{Kind: "mcp", CLI: "claude", Name: "x"}}
	m.syncing = true
	for _, k := range []string{"s", "a"} {
		if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}); cmd != nil {
			t.Errorf("%q started a second sync while one was running", k)
		}
	}
}

func TestRootTracksManageSyncDone(t *testing.T) {
	r := newTestRoot(t)
	r.Update(syncDoneMsg{err: errors.New("x")})
	if r.syncState != syncErrored {
		t.Errorf("state = %v", r.syncState)
	}
	r.Update(syncDoneMsg{})
	if r.syncState != syncOK {
		t.Errorf("state = %v", r.syncState)
	}
}

// An autosync or a Sync-screen apply landing while Manage's own sync runs
// must not mark that sync finished.
func TestManageSyncingIsClearedOnlyByItsOwnSync(t *testing.T) {
	m := newTestManage(t)
	m.Update(keyMsg("s"))
	if !m.syncing {
		t.Fatal("s did not start a sync")
	}
	m.Update(syncDoneMsg{lines: []string{"from the background"}})
	if !m.syncing {
		t.Error("another sync's result cleared syncing")
	}
	m.Update(syncDoneMsg{gen: m.syncGen, lines: []string{"mine"}})
	if m.syncing {
		t.Error("the sync's own result did not clear syncing")
	}
}

func TestAutoSyncDoneMsgPropagatesReportErrs(t *testing.T) {
	r := newTestRoot(t)
	r.Update(autoSyncDoneMsg{
		report: store.SyncReport{
			Errs: []error{errors.New("store skills source missing")},
		},
	})
	if r.syncState != syncErrored {
		t.Fatalf("syncState = %v, want syncErrored", r.syncState)
	}
	m := r.screens[ScreenManage].(*manageScreen)
	if !strings.Contains(m.err, "store skills source missing") {
		t.Errorf("manage err = %q, want report error", m.err)
	}
}

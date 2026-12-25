// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store"
)

// An untouched MCP argument containing a space is saved whole.
func TestMCPEditKeepsArgWithSpaces(t *testing.T) {
	m := newTestManage(t)
	l := store.Default()
	def := store.MCPDef{Command: "sh", Args: []string{"-c", "cd /tmp && exec my-server"}}
	if err := l.EditMCPDefs(t.Context(), func(d *store.MCPDefs) error { return d.Set("wrapped", def) }); err != nil {
		t.Fatal(err)
	}
	m.buildMcpEditForm("wrapped", def)
	m.form.fields[3].input.SetValue("SOME_TOKEN")
	if msg := m.submitForm()().(manageMutatedMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	defs, _ := l.LoadMCPDefs()
	if got := defs.Servers["wrapped"].Args; !slices.Equal(got, def.Args) {
		t.Errorf("args changed by an env-only edit: got %q, want %q", got, def.Args)
	}
}

// A failed sync stays visible on Manage after the reload it triggers.
func TestManageSyncErrorSurvivesReload(t *testing.T) {
	m := newTestManage(t)
	m.Update(syncDoneMsg{err: errors.New("materialize.lock.json: unexpected EOF")})
	m.Update(manageLoadedMsg{})
	if !strings.Contains(m.Status()+m.View(frameOf(wideWidth)), "unexpected EOF") {
		t.Errorf("sync error gone after reload; status = %q", m.Status())
	}
}

// The Sync screen's done view shows the run's Notes.
func TestSyncDoneShowsNotes(t *testing.T) {
	s := newSyncScreen(NewTheme())
	s.Update(syncApplyDoneMsg{lines: []string{"claude rules wrote"}, notes: []string{"rules block hand-edited — backed up to state/backups/x"}})
	if v := s.View(frameOf(wideWidth)); !strings.Contains(v, "backed up") {
		t.Errorf("applied notes not rendered:\n%s", v)
	}
}

// A failed save keeps the form the user typed.
func TestFailedSaveKeepsForm(t *testing.T) {
	m := newTestManage(t)
	if err := store.Default().EditMCPDefs(t.Context(), func(d *store.MCPDefs) error {
		return d.Set("dup", store.MCPDef{Command: "npx"})
	}); err != nil {
		t.Fatal(err)
	}
	m.tab = tabMCP
	m.openNewForm()
	m.form.fields[0].input.SetValue("dup")
	m.form.fields[1].input.SetValue("uvx")
	m.Update(m.submitForm()())
	if m.form == nil || m.form.Value(1) != "uvx" {
		t.Errorf("form discarded after save error %q", m.err)
	}
}

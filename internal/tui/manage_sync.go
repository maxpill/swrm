// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

// syncAutoMsg reports the new state of the on-launch sync switch.
type syncAutoMsg struct {
	on  bool
	err error
}

func setAutoSyncCmd(on bool) tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		err := l.Locked(context.Background(), func() error {
			m, err := store.LoadManifest(l.ManifestPath())
			if err != nil {
				return err
			}
			m.Sync.Auto = &on
			return m.Save(l.ManifestPath())
		})
		if err != nil {
			return syncAutoMsg{err: err}
		}
		return syncAutoMsg{on: on}
	}
}

type syncDoneMsg struct {
	gen     int
	lines   []string
	pending []store.Adoptable
	err     error
	// applied marks a sync run from the Sync screen.
	applied bool
	// skipped is an Auto sync the user has not opted in to; nothing ran.
	skipped bool
	// changes and notes count what the report holds, for its one-line summary.
	changes, notes int
}

// afterEdit is the sync that follows a change made here.
var afterEdit = syncer.Request{Trigger: syncer.Auto}

// runSync runs one pass of the sync engine for this screen.
func runSync(reg adapter.Registry, req syncer.Request, gen int) syncDoneMsg {
	res, err := syncer.Run(context.Background(), store.Default(), reg, req)
	if err != nil {
		return syncDoneMsg{gen: gen, err: err}
	}
	if !res.Ran {
		return syncDoneMsg{gen: gen, skipped: true}
	}
	return syncDoneMsg{gen: gen, lines: syncReportLines(res.SyncReport), pending: res.Pending, err: errors.Join(res.Errs...), changes: len(res.Lines), notes: len(res.Notes)}
}

// startSync runs Manage's own sync; only its result ends the spinner. After an
// edit it is Auto: without the opt-in nothing is written until s.
func (m *manageScreen) startSync(req syncer.Request) tea.Cmd {
	m.syncing = true
	m.syncGen++
	reg, gen := m.registry, m.syncGen
	return m.bg.track(func() tea.Msg { return runSync(reg, req, gen) })
}

// syncReportLines is what the Manage screen shows for a finished pass: the
// changes, then standing notes and errors.
func syncReportLines(rep store.SyncReport) []string {
	lines := rep.Lines
	if len(lines) == 0 {
		lines = []string{"already in sync"}
	}
	lines = append(lines, rep.Notes...)
	for _, e := range rep.Errs {
		lines = append(lines, "! "+e.Error())
	}
	return lines
}

func (m *manageScreen) syncFooter(t *Theme, width int) []string {
	var out, errs []string
	for _, l := range m.syncLog {
		if strings.HasPrefix(l, "!") {
			errs = append(errs, t.Err.Render(clip(l, width)))
		}
	}
	changes, notes := m.syncChanges, m.syncNotes
	if len(m.syncLog) > 0 && (changes+notes > 0 || len(errs) == 0) {
		summary := "already in sync"
		if changes > 0 {
			summary = plural(changes, "change")
		}
		if notes > 0 {
			summary += " · " + plural(notes, "note")
		}
		out = append(out, t.Dim.Render(clip(summary, width)))
	}
	return append(out, errs...)
}

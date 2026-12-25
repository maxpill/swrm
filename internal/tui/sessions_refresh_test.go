// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/trash"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

// collect runs a command the way the runtime does and returns every message it
// produced, so a batch can be inspected for the one that matters.
func collect(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range msg {
			out = append(out, collect(c)...)
		}
		return out
	case nil:
		return nil
	default:
		return []tea.Msg{msg}
	}
}

func hasCostsMsg(msgs []tea.Msg) bool {
	for _, m := range msgs {
		if _, ok := m.(costsMsg); ok {
			return true
		}
	}
	return false
}

// Rescan re-prices sessions, so a session created after launch gets its cost without a restart.
func TestRescanRepricesSessions(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())

	_, cmd := s.Update(keyMsg("r"))
	if !hasCostsMsg(collect(cmd)) {
		t.Error("r did not re-price sessions; the cost column would stay stale for the whole process")
	}
}

// Rescan rebuilds the content index once scans settle, so search covers sessions created after the first search.
func TestRescanRebuildsTheContentIndexOnceScansSettle(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.index = &search.Index{} // stand in for "a search has already happened"

	s.Update(keyMsg("r"))
	if !s.indexStale {
		t.Fatal("r did not mark the index stale")
	}

	// Two adapters still reporting: the rebuild must wait, because reindexing
	// a half-merged list would only have to be redone.
	s.scanning = 2
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "claude", Sessions: []adapter.Session{
		{CLI: "claude", ID: "1", Title: "first", LastActiveAt: time.Now()},
	}}})
	if !s.indexStale {
		t.Error("the index was rebuilt while a scan was still running")
	}
	if s.indexing {
		t.Error("indexing started before the session list settled")
	}

	// Last adapter in: now it rebuilds.
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "codex", Sessions: []adapter.Session{
		{CLI: "codex", ID: "2", Title: "second", LastActiveAt: time.Now()},
	}}})
	if s.indexStale {
		t.Error("indexStale was not cleared once the scan settled")
	}
	if !s.indexing {
		t.Error("the content index was not rebuilt after the scan settled")
	}
}

// Nothing has searched yet, so there is no index to refresh and building one
// eagerly would pay for a feature the user has not asked for.
func TestRescanDoesNotBuildAnIndexThatNeverExisted(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.index = nil

	s.Update(keyMsg("r"))
	s.scanning = 1
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "claude"}})

	if s.indexing {
		t.Error("rescan built a content index before anything searched")
	}
	if s.indexStale {
		t.Error("indexStale should be cleared once the scan settles, even with no index")
	}
}

func TestUndoDuringScanDefersRescan(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.scanning = 2

	s.Update(untrashedMsg{})
	if s.scanning != 2 || !s.rescanPending {
		t.Fatalf("undo mid-scan: scanning=%d pending=%v, want 2/true", s.scanning, s.rescanPending)
	}
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "a"}})
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "b"}})
	if s.rescanPending {
		t.Error("pending rescan was not fired once scanning reached 0")
	}
}

// A row must never exceed the width it was given. The optional columns are the
// easiest way to break that, and a row that wraps destroys the list's row
// accounting — every cursor position below it would be off by one.
func TestSessionRowFitsWidth(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	// Deliberately maximal: a long title, a long branch, the longest model name
	// in play, a four-digit message count and a four-digit cost.
	s.cache.Sessions = []adapter.Session{{
		CLI: "antigravity", ID: "zzz",
		Title:        strings.Repeat("long title ", 8),
		Cwd:          "/home/user/projects/some-deeply-nested-project",
		Branch:       "worktree-ui-redesign-2025-really-long",
		Model:        "claude-sonnet-4-6-20260101-preview",
		MessageCount: 4321,
		LastActiveAt: time.Now(),
	}}
	s.costs = map[string]float64{"antigravity/zzz": 9999.99}
	s.cache.Meta = map[string]*session.SessionMeta{
		"antigravity/zzz": {Pinned: true, Tags: []string{"infra", "urgent"}},
	}
	s.rebuild()

	for _, width := range []int{80, 100, 120, 160, 200} {
		s.width, s.height = width, 30
		for _, line := range strings.Split(s.View(frameOf(width)), "\n") {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("at width %d a row rendered %d cells wide:\n%q", width, got, line)
			}
		}
	}
}

// The optional columns are blank when unrecorded, never a zero or a dash: a
// session whose CLI records no branch is not a session on no branch, and an
// invented value in a column that is true elsewhere is a lie.
func TestOptionalColumnsAreBlankNotZero(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.cache.Sessions = []adapter.Session{
		{CLI: "opencode", ID: "no-git", Title: "no branch recorded", LastActiveAt: time.Now()},
	}
	s.rebuild()
	s.width, s.height = ultraWidth, 30

	out := ansi.Strip(s.View(frameOf(ultraWidth)))
	for _, forbidden := range []string{" 0 ", "n/a", "—", "unknown"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("an unrecorded column rendered %q rather than blank:\n%s", forbidden, out)
		}
	}
}

func TestSessionColumnsScaleWithThePane(t *testing.T) {
	if got := sessionColumns(40); got != (columnSet{}) {
		t.Errorf("a 40-wide pane offered columns: %+v", got)
	}
	if got := sessionColumns(54); got != (columnSet{}) {
		t.Errorf("a 54-wide pane (a 120-col split) must keep titles readable, got %+v", got)
	}
	if got := sessionColumns(80); got.project == 0 || got.msgs == 0 || got.model != 0 {
		t.Errorf("an 80-wide pane has room for the project and message count, got %+v", got)
	}
	if got := sessionColumns(90); got.model == 0 || got.branch != 0 {
		t.Errorf("a 90-wide pane adds the model, got %+v", got)
	}
	if got := sessionColumns(110); got.branch == 0 {
		t.Errorf("a 110-wide pane should carry every column, got %+v", got)
	}
}

// The cursor follows the selected session across a scan, so enter, trash and export act on the row the user sees.
func TestScanResultKeepsTheSelectedSession(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	now := time.Now()
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "claude", Sessions: []adapter.Session{
		{CLI: "claude", ID: "a", Title: "a", LastActiveAt: now.Add(-time.Minute)},
		{CLI: "claude", ID: "b", Title: "b", LastActiveAt: now.Add(-2 * time.Minute)},
	}}})
	for i, r := range s.rows {
		if !r.isHeader && !r.isNewChat && r.session.ID == "b" {
			s.cursor = i
		}
	}
	s.Update(scanResultMsg{result: session.ScanResult{CLIID: "codex", Sessions: []adapter.Session{
		{CLI: "codex", ID: "n", Title: "newer", LastActiveAt: now},
	}}})
	if cur, ok := s.selected(); !ok || cur.ID != "b" {
		t.Fatalf("selected = %q, want b", cur.ID)
	}
}

// A scan that listed a session before it was trashed would put it back, so the
// trash schedules a rescan exactly as an undo does.
func TestTrashDuringScanDefersRescan(t *testing.T) {
	s := newTestSessions(t)
	s.scanning = 1
	victim := s.cache.Sessions[0]
	s.Update(trashedMsg{entry: trash.Entry{CLI: victim.CLI, SessionID: victim.ID}})
	if !s.rescanPending {
		t.Fatal("trash mid-scan did not schedule a rescan")
	}
}

// Esc out of a content search must not leave its excerpts painted over the
// unfiltered list.
func TestEscClearsContentHits(t *testing.T) {
	s := newTestSessions(t)
	s.filtering = true
	s.contentHits = map[string]contentHit{"claude/ddd": {score: 1}}
	s.snippetsFor = "x"
	s.Update(keyMsg("esc"))
	if s.contentHits != nil || s.snippetsFor != "" {
		t.Errorf("esc kept hits %v / %q", s.contentHits, s.snippetsFor)
	}
}

func TestUndoAfterScanRescans(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.scanning = 0
	if _, cmd := s.Update(untrashedMsg{}); cmd == nil {
		t.Fatal("undo with no scan running started no rescan; the restored session never reappears")
	}
}

func TestAnOldListNoteGoesWithTheNextKey(t *testing.T) {
	s := newTestSessions(t)
	s.note = "exported → /a/long/path"
	s.Update(keyMsg("j"))
	if s.note != "" {
		t.Errorf("note = %q", s.note)
	}
	s.resuming, s.note = true, "resuming claude…"
	s.Update(keyMsg("j"))
	if s.note == "" {
		t.Error("a launch being planned lost its note")
	}
}

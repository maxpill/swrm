// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

func (s *sessionsScreen) updateTag(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		cmd := s.toggleTag(strings.TrimSpace(s.tag.Value()))
		s.tagging = false
		s.tag.Blur()
		return cmd
	case "esc":
		s.tagging = false
		s.tag.Blur()
		return nil
	}
	var cmd tea.Cmd
	s.tag, cmd = s.tag.Update(msg)
	return cmd
}

func (s *sessionsScreen) updateList(msg tea.KeyMsg) tea.Cmd {
	if !s.resuming {
		s.note = ""
	}
	switch {
	case s.onNewChat() && key.Matches(msg, s.keys.PrevBackend):
		s.cycleBackend(-1)
		return nil
	case s.onNewChat() && key.Matches(msg, s.keys.NextBackend):
		s.cycleBackend(1)
		return nil
	case key.Matches(msg, s.keys.Up):
		s.moveCursor(-1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.Down):
		s.moveCursor(1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.Top):
		s.cursor = 0
		s.skipHeading(1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.Bottom):
		s.cursor = len(s.rows) - 1
		s.skipHeading(-1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.Filter):
		return s.startFilter()
	case key.Matches(msg, s.keys.Scope):
		return s.toggleScope()
	case msg.String() == "esc":
		if s.filter.Value() != "" {
			return s.clearFilter()
		}
		if s.scope != "" {
			return s.toggleScope()
		}
		return nil
	case key.Matches(msg, s.keys.Accounts):
		return s.startAccountPicker()
	case key.Matches(msg, s.keys.Tag):
		if cur, ok := s.selected(); ok {
			s.tagging = true
			s.tagTarget = cur
			s.tag.SetValue("")
			s.tag.Focus()
			return textinput.Blink
		}
	case key.Matches(msg, s.keys.Pin):
		if cur, ok := s.selected(); ok {
			meta := s.meta(cur)
			meta.Pinned = !meta.Pinned
			save := s.saveCmd()
			s.rebuild()
			return save
		}
	case key.Matches(msg, s.keys.Trash):
		if cur, ok := s.selected(); ok {
			s.confirmTrash = true
			s.trashTarget = cur
		}
	case key.Matches(msg, s.keys.Fork):
		if cur, ok := s.selected(); ok && !s.onNewChat() {
			return s.startListFork(cur)
		}
	case key.Matches(msg, s.keys.Undo):
		if s.lastTrashed == nil {
			s.note = "nothing to undo"
			return nil
		}
		return s.bg.track(undoTrashCmd(*s.lastTrashed))
	case key.Matches(msg, s.keys.PageUp):
		s.pageCursor(-1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.PageDown):
		s.pageCursor(1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.HalfUp):
		s.halfPageCursor(-1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.HalfDown):
		s.halfPageCursor(1)
		return s.previewSelected()
	case key.Matches(msg, s.keys.Order):
		s.sortByCost = !s.sortByCost
		s.rebuild()
		return s.previewSelected()
	case key.Matches(msg, s.keys.Rescan):
		if s.scanning > 0 {
			// A second fan-out would reset the counter under the first, so
			// "done", the save and the reindex would fire before either finished.
			return nil
		}
		// A rescan refreshes everything derived from the session list, not just the list:
		// costs and the content index are derived from it too.
		s.indexStale = true
		return tea.Batch(s.scanCmd(), s.spin.Tick, s.costsCmd())
	case key.Matches(msg, s.keys.Read):
		if cur, ok := s.selected(); ok {
			return s.openReader(cur)
		}
	case key.Matches(msg, s.keys.Export):
		if cur, ok := s.selected(); ok {
			s.handoff = nil
			return s.startExportPicker(cur, s.costs[session.Key(cur)])
		}
	case key.Matches(msg, s.keys.Handoff):
		if cur, ok := s.selected(); ok {
			return s.startHandoff(cur)
		}
	case key.Matches(msg, s.keys.Open):
		if s.resuming {
			return nil
		}
		if s.onNewChat() {
			return s.startNewChat()
		}
		if cur, ok := s.selected(); ok {
			if s.rows[s.cursor].inside {
				return s.openReader(cur)
			}
			a, found := adapter.ByID(cur.CLI)
			if !found {
				return nil
			}
			return s.resumeSession(a, cur)
		}
	case key.Matches(msg, peekUp):
		s.peek(-3)
	case key.Matches(msg, peekDown):
		s.peek(3)
	}
	return nil
}

// click selects the list row under the mouse, and opens the reader on one that
// already is, or on the conversation in the pane. Anything with its own prompt or
// input open ignores it. y counts from the first line under the header.
func (s *sessionsScreen) click(x, y int) tea.Cmd {
	if s.reader != nil && s.handoff == nil && s.exportPicker == nil && !s.reader.searching && !s.reader.confirmFork {
		return s.reader.click(x, y)
	}
	if s.filtering {
		y-- // the search box takes the first line
	}
	if s.overlayOpen() || y < 0 || y >= s.height-chromeHeight {
		return nil
	}
	if cur, ok := s.selected(); ok && x >= s.listWidth(s.width) {
		return s.openReader(cur)
	}
	i := s.windowStart + y
	if i >= len(s.rows) {
		return nil
	}
	if s.rows[i].excerpt != nil {
		i-- // it belongs to the session above it
	}
	if s.rows[i].isHeader {
		return nil
	}
	if cur, ok := s.selected(); ok && i == s.cursor {
		return s.openReader(cur)
	}
	s.cursor = i
	return s.previewSelected()
}

// openReader loads a session into the full-transcript overlay.
func (s *sessionsScreen) openReader(sess adapter.Session) tea.Cmd {
	a, ok := adapter.ByID(sess.CLI)
	if !ok || !a.Capabilities().StructuredTranscript {
		s.note = sess.CLI + " has no structured transcript to read"
		return nil
	}
	s.tour = nil
	r := newReader(s.t, sess, s.home, &s.readerPrefs, s.width, max(1, s.height-chromeHeight))
	s.readerGen++
	r.gen = s.readerGen
	// A session found by what was said opens on it, so the reason it came up is
	// the first thing on screen.
	if slices.ContainsFunc(s.rows, func(row visibleRow) bool {
		return row.inside && session.Key(row.session) == session.Key(sess)
	}) {
		r.query = readerTerm(s.query)
	}
	s.reader = r
	return s.startReaderLoad(sess, r.gen)
}

// readerTerm is the word the index matched on that the reader opens at: the
// longest, since a short one hits inside other words.
func readerTerm(q search.Query) string {
	best := ""
	for _, t := range search.SnippetTerms(q) {
		if len([]rune(t)) > len([]rune(best)) {
			best = t
		}
	}
	if best == "" && len(q.Terms) > 0 {
		best = q.Terms[0]
	}
	return best
}

// moveCursor steps by delta, clamped to the list, landing on the nearest
// session past any group heading — so a page or wheel step near an end still
// reaches the first or last row.
func (s *sessionsScreen) moveCursor(delta int) {
	if len(s.rows) == 0 || delta == 0 {
		return
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	next := min(max(s.cursor+delta, 0), len(s.rows)-1)
	for _, dir := range []int{step, -step} {
		for i := next; i >= 0 && i < len(s.rows); i += dir {
			if !s.rows[i].isHeader {
				s.cursor = i
				return
			}
		}
	}
}

func (s *sessionsScreen) pageCursor(dir int) {
	delta := max(1, s.height-chromeHeight)
	s.moveCursor(dir * delta)
}

func (s *sessionsScreen) halfPageCursor(dir int) {
	delta := max(1, (s.height-chromeHeight)/2)
	s.moveCursor(dir * delta)
}

// skipHeading nudges the cursor off a heading in the given direction.
func (s *sessionsScreen) skipHeading(delta int) {
	for s.cursor >= 0 && s.cursor < len(s.rows) && s.rows[s.cursor].isHeader {
		s.cursor += delta
	}
	s.cursor = clampIndex(s.cursor, len(s.rows))
}

func clampIndex(i, n int) int {
	if n == 0 {
		return 0
	}
	return min(max(i, 0), n-1)
}

func (s *sessionsScreen) selected() (adapter.Session, bool) {
	if s.cursor < 0 || s.cursor >= len(s.rows) {
		return adapter.Session{}, false
	}
	r := s.rows[s.cursor]
	if r.isHeader || r.isNewChat {
		return adapter.Session{}, false
	}
	return r.session, true
}

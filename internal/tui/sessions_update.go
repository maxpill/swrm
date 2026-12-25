// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/session"
)

func (s *sessionsScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		s.handoff.resizeFull(s.width, s.height)
		s.handoff.fitNote(s.width)
		if s.exportPicker != nil {
			s.exportPicker.setWidth(s.width)
		}
		if s.reader != nil {
			s.reader.setSize(s.width, max(1, s.height-chromeHeight))
		}
		s.resizeSeq++
		seq := s.resizeSeq
		return s, tea.Tick(resizeDebounce, func(time.Time) tea.Msg { return resizeTickMsg{seq: seq} })

	case resizeTickMsg:
		switch {
		case msg.seq != s.resizeSeq:
			return s, nil
		case s.reader == nil:
			return s, s.previewSelected()
		case s.reader.needsRender():
			return s, s.reader.renderCmd()
		}
		return s, nil

	case liveMsg:
		return s, s.applyLive(msg)

	case liveFocusedMsg:
		s.liveFocused(msg)
		return s, nil

	case liveNotifiedMsg:
		if msg.err != nil {
			s.setNote(msg.err.Error())
		}
		return s, nil

	case readerLoadedMsg:
		r := s.reader
		if r == nil || session.Key(r.sess) != msg.key || r.gen != msg.gen {
			return s, nil // the reader closed, or moved on, while this was in flight
		}
		if msg.err == nil {
			r.print = msg.print
		}
		return s, r.loaded(msg.msgs, msg.err)

	case readerRenderedMsg:
		r := s.reader
		if r == nil || !r.accepts(msg) {
			return s, nil
		}
		r.adopt(msg)
		if r.following {
			return s, nil
		}
		r.following = true
		return s, followCmd(r)

	case openChatMsg:
		return s, s.openTour(msg)

	case readerFollowMsg:
		return s, s.follow(msg)

	case spinner.TickMsg:
		if s.scanning == 0 && !s.indexing && (s.handoff == nil || !s.handoff.busy()) && (s.forkList == nil || !s.forkList.loading) {
			return s, nil
		}
		var cmd tea.Cmd
		s.spin, cmd = s.spin.Update(msg)
		return s, cmd

	case scanResultMsg:
		if s.scanning > 0 {
			s.scanning--
		}
		if msg.result.Mergeable() {
			s.cache.MergeResult(msg.result)
			s.rebuild()
			if s.index != nil || s.indexing {
				s.indexStale = true
			}
		}
		if msg.result.Err != nil {
			s.note = msg.result.CLIID + " scan failed: " + msg.result.Err.Error()
		}
		if s.scanning == 0 {
			save := s.saveCmd()
			if s.rescanPending {
				s.rescanPending = false
				return s, tea.Batch(save, s.scanCmd(), s.spin.Tick)
			}
			// Now that the list has settled, refresh the content index if one
			// exists. search.Update is fingerprint-incremental, so this only
			// re-reads transcripts that actually changed.
			if s.indexStale && s.index != nil && !s.indexing {
				s.indexStale = false
				s.indexing = true
				return s, tea.Batch(save, s.previewSelected(), s.spin.Tick, buildIndexCmd(s.cache.Sessions))
			}
			if !s.indexing {
				s.indexStale = false // a build in flight rebuilds once it lands
			}
			return s, tea.Batch(save, s.previewSelected())
		}
		return s, s.previewSelected()

	case costsMsg:
		if msg.gen != s.costsReq {
			return s, nil
		}
		if msg.err != nil {
			s.note = "costs unavailable: " + msg.err.Error()
			return s, nil
		}
		s.costs = msg.costs
		s.rebuild() // day headings total it, and cost order sorts by it
		return s, s.previewSelected()

	case handoffErrMsg:
		s.setNote("handoff failed: " + msg.err.Error())
		return s, nil

	case handoffLoadedMsg, handoffPreviewMsg, handoffSummaryMsg:
		return s, s.updateHandoffMsg(msg)

	case variantPickerLoadedMsg:
		if s.modalOpen() {
			return s, nil
		}
		s.openAccountPicker(msg)
		return s, nil

	case variantSwitchedMsg:
		return s, s.applyVariantSwitched(msg)

	case cliChangedMsg:
		if msg.err != nil {
			return s, nil
		}
		return s, s.newChatTargetsCmd()

	case exportPickerDirMsg:
		if s.exportPicker == nil || msg.dir != s.exportPicker.cwd {
			return s, nil
		}
		s.exportPicker.rows = msg.rows
		if msg.err != nil {
			// A missing cwd after auto-mkdir is rare; surface it but keep
			// the picker open so the user can recover via / or 1-4.
			s.exportPicker.err = msg.err.Error()
		} else {
			s.exportPicker.err = ""
		}
		if s.exportPicker.idx < 0 || s.exportPicker.idx >= len(s.exportPicker.rows) {
			s.exportPicker.idx = 0
		}
		return s, nil

	case exportDoneMsg:
		if msg.err != nil {
			s.note = "export failed: " + msg.err.Error()
		} else {
			s.note = "exported → " + msg.path
		}
		// The reader's footer shows its own note, not the list's.
		if s.reader != nil {
			s.reader.note = s.note
		}
		return s, nil

	case uiStateMsg:
		// Only honour a saved launch target that still exists.
		s.savedBackend = msg.cli
		s.lastHandoff = msg.lastHandoff
		if msg.err != nil {
			s.setNote(msg.err.Error() + " · the budget and saved choices are off until it is fixed")
		}
		if msg.cli != "" && slices.Contains(s.newChatTargetIDs(), msg.cli) {
			s.newChatBackend = msg.cli
			s.preferBound()
		}
		return s, nil

	case newChatTargetsMsg:
		if msg.gen != s.targetsReq {
			return s, nil
		}
		s.newChatTargets = msg.targets
		s.bound = msg.bound
		s.installed, s.detected = msg.installed, true
		refresh := s.refreshHandoffTargets()
		// The saved backend may be a preset that was not resolved yet when
		// the UI state landed.
		ids := s.newChatTargetIDs()
		if !s.backendChosen && s.savedBackend != "" && slices.Contains(ids, s.savedBackend) {
			s.newChatBackend = s.savedBackend
		} else if (!s.backendChosen && s.savedBackend == "") || !slices.Contains(ids, s.newChatBackend) {
			s.newChatBackend = s.defaultNewChatBackend()
		}
		s.preferBound()
		var save tea.Cmd
		if sw := s.repoint; sw != nil {
			s.repoint = nil
			if id := targetIDFor(s.newChatTargets, sw.cli, sw.name); id != "" {
				s.newChatBackend, s.savedBackend = id, id
				save = s.bg.track(saveUIStateCmd(id))
			}
		}
		return s, tea.Batch(refresh, save)

	case previewMsg:
		if msg.pkey == s.previewSel {
			// The selected render is over: a later miss may start another.
			s.cancelPreview()
			if msg.canceled {
				// The selection came back while the cancelled render was still out.
				return s, s.previewSelected()
			}
		}
		if cur, ok := s.selected(); ok && !msg.canceled && session.Key(cur) == msg.key && previewKey(cur) == msg.pkey {
			s.showPreview(msg.pkey, msg.ex)
			if msg.ex.width != s.paneWidth() {
				return s, s.previewSelected()
			}
		}
		return s, nil

	case prefetchTickMsg:
		if msg.seq != s.prefetchSeq {
			return s, nil
		}
		var ctx context.Context
		ctx, s.prefetchCancel = context.WithCancel(context.Background())
		return s, s.prefetchCmd(ctx, s.neighbors())

	case snippetTickMsg:
		if msg.seq != s.snippetSeq {
			return s, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		s.snippetCancel = cancel
		return s, snippetsCmd(ctx, cancel, msg.seq, msg.results, msg.q, msg.raw)

	case snippetsMsg:
		// Discard excerpts for a query that has already been typed past.
		if msg.seq != s.snippetSeq || msg.forQuery != s.filter.Value() || s.contentHits == nil {
			return s, nil
		}
		s.snippetsFor = msg.forQuery
		for key, m := range msg.byKey {
			if hit, ok := s.contentHits[key]; ok {
				hit.snippet = m
				s.contentHits[key] = hit
			}
		}
		s.rebuild()
		return s, s.previewSelected()

	case indexBuiltMsg:
		s.indexing = false
		if msg.err != nil {
			s.note = "index failed: " + msg.err.Error()
			return s, nil
		}
		s.index = msg.index
		if s.indexStale && s.scanning == 0 {
			s.indexStale = false
			s.indexing = true
			return s, tea.Batch(s.applyFilter(), s.spin.Tick, buildIndexCmd(s.cache.Sessions))
		}
		return s, s.applyFilter()

	case copiedMsg:
		if s.reader != nil {
			switch {
			case msg.err != nil:
				s.reader.note = "copy failed: " + msg.err.Error()
			case msg.osc52 != "":
				s.reader.note = "asked the terminal to copy " + msg.what
			default:
				s.reader.note = "copied " + msg.what
			}
		}
		return s, nil

	case forkDoneMsg:
		if s.reader != nil {
			s.reader.note = ""
		}
		if msg.err != nil {
			if msg.fork.ID == "" {
				s.note = "fork failed: " + msg.err.Error()
				if s.reader != nil {
					s.reader.note = s.note
				}
				return s, nil
			}
			s.note = "fork created, but could not launch: " + msg.err.Error()
			if s.reader != nil {
				s.reader.note = s.note
			}
			return s, s.listFork(msg.origin, msg.fork)
		}
		if msg.launchErr != nil {
			s.note = "fork created, but new tab failed: " + msg.launchErr.Error()
			if s.reader != nil {
				s.reader.note = s.note
			}
		} else {
			s.note = "fork opened in a new tab"
			if s.reader != nil {
				s.reader.note = s.note
			}
		}
		if msg.warning != "" && msg.launchErr == nil {
			s.note += ": " + msg.warning
			if s.reader != nil {
				s.reader.note = s.note
			}
		}
		return s, s.listFork(msg.origin, msg.fork)

	case forkListLoadedMsg:
		if s.forkList == nil || session.Key(s.forkList.sess) != msg.key {
			return s, nil
		}
		s.forkList.loading = false
		s.forkList.msgs = msg.msgs
		s.forkList.target = msg.target
		s.forkList.method = msg.method
		s.forkList.seed = msg.seed
		s.forkList.err = msg.err
		if msg.err == nil && len(msg.msgs) == 0 {
			s.forkList.err = fmt.Errorf("this conversation has no readable turns")
		}
		if msg.err == nil && s.forkList.sess.CLI != "antigravity" {
			if anchor, _ := lastCompleteAnchor(msg.msgs); anchor == "" {
				s.forkList.err = fmt.Errorf("no complete turn to fork")
			}
		}
		return s, nil

	case forkListDoneMsg:
		if msg.err != nil {
			if msg.fork.ID == "" {
				s.note = "fork failed: " + msg.err.Error()
				return s, nil
			}
			s.note = "fork created, but could not launch: " + msg.err.Error()
			return s, s.listFork(msg.origin, msg.fork)
		}
		if msg.fork.ID != "" {
			if msg.launchErr != nil {
				s.note = "fork created, but new tab failed: " + msg.launchErr.Error()
			} else {
				s.note = "fork opened in a new tab"
				if msg.warning != "" {
					s.note += ": " + msg.warning
				}
			}
			return s, s.listFork(msg.origin, msg.fork)
		}
		if msg.launchErr != nil {
			s.note = "fork failed: " + msg.launchErr.Error()
		} else if msg.seeded && msg.origin.CLI == "antigravity" {
			s.note = "text seed opened in a new tab; Antigravity internal state was not copied"
		} else if msg.seeded {
			s.note = "text seed opened in a new tab"
		} else {
			s.note = "fork opened in a new tab"
		}
		if msg.warning != "" && msg.launchErr == nil {
			s.note += ": " + msg.warning
		}
		return s, nil

	case tabLaunchDoneMsg:
		note := msg.cli + " opened in a new tab"
		switch {
		case msg.err != nil && msg.written:
			note = "handoff written, but could not open new tab: " + msg.err.Error()
		case msg.err != nil:
			note = "could not open new tab: " + msg.err.Error()
		case msg.warning != "":
			note += ": " + msg.warning
		}
		s.setNote(note)
		return s, nil

	case resumeFailedMsg:
		s.resuming = false
		note := msg.err.Error()
		if errors.Is(msg.err, session.ErrDirGone) && s.workDir != "" {
			note += " · c continues it in " + s.workDir
		}
		s.setNote(note)
		return s, nil

	case trashedMsg:
		if msg.err != nil {
			s.note = "trash failed: " + msg.err.Error()
			return s, nil
		}
		e := msg.entry
		s.lastTrashed = &e
		s.note = fmt.Sprintf("trashed %s (%d files) · u to undo", humanBytes(e.Bytes), len(e.Files))
		if msg.note != "" {
			s.note = msg.note
		}
		save := s.dropSession(e.CLI, e.SessionID)
		// A scan that listed the session before it moved would bring it back.
		if s.scanning > 0 {
			s.rescanPending = true
		}
		return s, tea.Batch(save, s.previewSelected())

	case cacheSaveFailedMsg:
		s.note = "could not save pins and tags (kept for the next save): " + msg.err.Error()
		return s, nil

	case untrashedMsg:
		if msg.err != nil {
			s.note = "undo failed: " + msg.err.Error()
			return s, nil
		}
		s.lastTrashed = nil
		s.note = "restored"
		if s.scanning > 0 {
			s.rescanPending = true
			return s, nil
		}
		return s, tea.Batch(s.scanCmd(), s.spin.Tick)
	case tea.MouseMsg:
		mouse := tea.MouseEvent(msg)
		if mouse.Button == tea.MouseButtonLeft && mouse.Action == tea.MouseActionPress {
			return s, s.click(mouse.X, mouse.Y-headerHeight)
		}
		if !mouse.IsWheel() {
			return s, nil
		}
		if h := s.handoff; h != nil && h.full != nil {
			switch mouse.Button {
			case tea.MouseButtonWheelUp:
				h.full.LineUp(3)
			case tea.MouseButtonWheelDown:
				h.full.LineDown(3)
			}
			return s, nil
		}
		if s.handoff != nil || s.forkList != nil {
			return s, nil
		}
		if s.exportPicker != nil {
			if mouse.Button == tea.MouseButtonWheelUp {
				s.exportPicker.idx = max(0, s.exportPicker.idx-1)
			} else if mouse.Button == tea.MouseButtonWheelDown && len(s.exportPicker.rows) > 0 {
				s.exportPicker.idx = min(len(s.exportPicker.rows)-1, s.exportPicker.idx+1)
			}
			return s, nil
		}
		if s.reader != nil {
			switch mouse.Button {
			case tea.MouseButtonWheelUp:
				s.reader.vp.LineUp(3)
			case tea.MouseButtonWheelDown:
				s.reader.vp.LineDown(3)
			}
			s.reader.syncCursor()
			return s, nil
		}
		if s.accountPicker != nil {
			s.accountPicker.list.move(wheelStep(msg) / 3)
			return s, nil
		}
		// Under a prompt the wheel must not move the selection the prompt is about.
		if s.confirmTrash || s.tagging {
			return s, nil
		}
		if s.width >= 100 && mouse.X > s.listWidth(s.width) {
			switch mouse.Button {
			case tea.MouseButtonWheelUp:
				s.peek(-3)
			case tea.MouseButtonWheelDown:
				s.peek(3)
			}
			return s, nil
		}
		switch mouse.Button {
		case tea.MouseButtonWheelUp:
			s.moveCursor(-3)
			return s, s.previewSelected()
		case tea.MouseButtonWheelDown:
			s.moveCursor(3)
			return s, s.previewSelected()
		}
		return s, nil

	case tea.KeyMsg:
		// Overlays are checked in order before the list's keys: each has its own confirmations
		// and search, and none may be shadowed by the list's.
		if s.handoff != nil {
			return s, s.updateHandoff(msg)
		}
		if s.forkList != nil {
			return s, s.updateForkList(msg)
		}
		if s.exportPicker != nil {
			return s, s.updateExportPicker(msg)
		}
		if s.reader != nil {
			return s, s.updateReader(msg)
		}
		if s.accountPicker != nil {
			return s, s.updateAccountPicker(msg)
		}
		if s.confirmTrash {
			return s, s.updateConfirmTrash(msg)
		}
		if s.filtering {
			return s, s.updateFilter(msg)
		}
		if s.tagging {
			return s, s.updateTag(msg)
		}
		return s, s.updateList(msg)
	}
	return s, nil
}

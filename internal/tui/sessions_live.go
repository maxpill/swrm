// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"maps"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/live"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/terminaltab"
)

// liveFirst holds the first read back until the first frame is out.
const liveFirst = 200 * time.Millisecond

type (
	liveMsg struct {
		sessions []adapter.LiveSession
		err      error
	}
	liveFocusedMsg struct {
		key string
		err error
	}
	liveNotifiedMsg struct{ err error }
)

// readLive and focusTab are the outside world; tests replace them.
var (
	readLive = func() ([]adapter.LiveSession, error) { return live.Read(context.Background(), adapter.All()) }
	focusTab = terminaltab.Focus
)

func liveCmd(after time.Duration) tea.Cmd {
	return tea.Tick(after, func(time.Time) tea.Msg {
		ss, err := readLive()
		return liveMsg{sessions: ss, err: err}
	})
}

// applyLive takes one read of the running sessions and starts the next. A
// failed read keeps the last one: a session is not over because ps was slow.
func (s *sessionsScreen) applyLive(msg liveMsg) tea.Cmd {
	next := liveCmd(live.Every)
	if msg.err != nil && len(msg.sessions) == 0 {
		return next
	}
	before, first := s.live, s.live == nil
	s.live = live.ByKey(msg.sessions)
	order := make([]string, 0, len(msg.sessions))
	for _, l := range msg.sessions {
		order = append(order, live.Key(l))
	}
	if maps.Equal(before, s.live) && slices.Equal(order, s.liveOrder) {
		return next
	}
	s.liveOrder = order
	s.rebuild()
	cmds := []tea.Cmd{next, s.previewSelected()}
	if !first {
		for _, l := range live.Finished(before, s.live) {
			cmds = append(cmds, s.notifyCmd(l))
		}
	}
	// A state that moved means a transcript that did, or one not listed yet.
	if !first && s.liveMoved(before) && s.scanning == 0 {
		cmds = append(cmds, s.scanCmd(), s.spin.Tick)
	}
	return tea.Batch(cmds...)
}

func (s *sessionsScreen) liveMoved(before map[string]adapter.LiveSession) bool {
	for k, l := range s.live {
		if was, ok := before[k]; !ok || was.State != l.State {
			return true
		}
	}
	return false
}

func (s *sessionsScreen) notifyCmd(l adapter.LiveSession) tea.Cmd {
	title := ""
	if known := s.cache.ByKey(live.Key(l)); known != nil {
		title = known.Title
	}
	head, body := live.Notice(l, title)
	return func() tea.Msg {
		if config.LoadUIState().NotifyOff {
			return nil
		}
		release, ok := live.ClaimNotifier()
		if !ok {
			return nil // `swrm watch` or another swrm says it
		}
		defer release()
		return liveNotifiedMsg{err: live.Notify(context.Background(), head, body)}
	}
}

// goToLive answers enter on a session some terminal already has open: its tab
// comes to the front rather than a second process writing the same transcript.
// It is nil for a session to resume, a running one included once the user has
// been told and presses enter again.
func (s *sessionsScreen) goToLive(sess adapter.Session) tea.Cmd {
	key := session.Key(sess)
	l, running := s.live[key]
	if !running || s.openAnyway == key {
		s.openAnyway = ""
		return nil
	}
	return func() tea.Msg {
		return liveFocusedMsg{key: key, err: focusTab(l.TTY)}
	}
}

func (s *sessionsScreen) liveFocused(msg liveFocusedMsg) {
	if msg.err == nil {
		s.setNote("went to its tab")
		return
	}
	s.openAnyway = msg.key
	s.setNote("already open: " + msg.err.Error() + " · enter again opens it a second time")
}

// liveMark is the glyph that stands in a running session's row.
func liveMark(ink rowInk, state adapter.LiveState) string {
	switch state {
	case adapter.LiveWaiting:
		return ink.Warn().Render("!")
	case adapter.LiveFailed:
		return ink.Err().Render("✗")
	case adapter.LiveWorking:
		return ink.Good().Render("●")
	}
	return ink.Dim().Render("○")
}

// liveSays is the state in words, led by nothing for one that just works.
func liveSays(ink rowInk, l adapter.LiveSession) string {
	switch l.State {
	case adapter.LiveWaiting:
		says := live.Says(l)
		if l.Reason != "" {
			says += " (" + onOneLine(l.Reason) + ")"
		}
		return ink.Warn().Render(says) + ink.Faint().Render(" · ")
	case adapter.LiveFailed:
		return ink.Err().Render(live.Says(l)) + ink.Faint().Render(" · ")
	case adapter.LiveIdle, adapter.LiveUnknown:
		return ink.Dim().Render(live.Says(l)) + ink.Faint().Render(" · ")
	}
	return ""
}

// takeActive moves the running sessions out of a timeline, in the order live
// ranks them.
func (s *sessionsScreen) takeActive(hits []scored) (active, rest []scored) {
	for _, h := range hits {
		if _, ok := s.live[session.Key(h.sess)]; ok {
			active = append(active, h)
		} else {
			rest = append(rest, h)
		}
	}
	slices.SortStableFunc(active, func(a, b scored) int {
		return slices.Index(s.liveOrder, session.Key(a.sess)) - slices.Index(s.liveOrder, session.Key(b.sess))
	})
	return active, rest
}

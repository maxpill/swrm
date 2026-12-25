// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/adapter"
)

// followEvery is how often an open transcript is checked for new turns.
const followEvery = 2 * time.Second

// readerFollowMsg is the state of the open transcript's file; r says which open
// it belongs to.
type readerFollowMsg struct {
	r     *reader
	print string
}

// followCmd looks at the transcript's file once, followEvery from now.
func followCmd(r *reader) tea.Cmd {
	path := r.sess.SourcePath
	return tea.Tick(followEvery, func(time.Time) tea.Msg {
		return readerFollowMsg{r: r, print: sourcePrint(path)}
	})
}

// sourcePrint is a transcript file's fingerprint, blank when the session has no
// file of its own.
func sourcePrint(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return adapter.DBFingerprint(path, st)
}

// follow keeps an open transcript current while its session is being written:
// at the end new turns come in, further up a note says they are there.
func (s *sessionsScreen) follow(msg readerFollowMsg) tea.Cmd {
	r := s.reader
	if r != msg.r || msg.print == "" || transcriptBytes(adapter.Session{Fingerprint: msg.print}) > prefetchMaxBytes {
		return nil
	}
	next := followCmd(r)
	switch {
	case msg.print == r.print || r.loading:
		return next
	case r.atEnd() && !r.searching && !r.confirmFork && s.handoff == nil:
		return tea.Batch(next, s.reloadReader())
	}
	r.behind = true
	return next
}

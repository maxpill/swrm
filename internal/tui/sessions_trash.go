// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/trash"
)

type trashedMsg struct {
	entry trash.Entry
	// note carries a partial success: the files moved, but the CLI could not be
	// asked to forget the session.
	note string
	err  error
}

type untrashedMsg struct{ err error }

// trashCmd moves a session's files into the graveyard and then, where the CLI
// keeps state a file move cannot reach, asks it to forget the session too.
//
// The order matters: trash first, so the transcript is recoverable before
// anything irreversible is asked of the vendor. A failed Delete is reported but
// does not fail the trash — the conversation is already safely moved, and
// leaving an index row behind is a smaller problem than a half-done removal.
func trashCmd(sess adapter.Session) tea.Cmd {
	return func() tea.Msg {
		e, err := trash.Move(sess)
		if err != nil {
			return trashedMsg{entry: e, err: err}
		}
		if a, ok := adapter.ByID(sess.CLI); ok && a.Capabilities().Delete {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if derr := a.Delete(ctx, sess); derr != nil {
				return trashedMsg{entry: e, note: "trashed, but " + sess.CLI + " still lists it: " + derr.Error()}
			}
		}
		return trashedMsg{entry: e}
	}
}

func undoTrashCmd(e trash.Entry) tea.Cmd {
	return func() tea.Msg {
		_, err := trash.Restore(e.CLI, e.SessionID)
		return untrashedMsg{err: err}
	}
}

func (s *sessionsScreen) updateConfirmTrash(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "y", "Y":
		s.confirmTrash = false // a second y must not trash it twice
		for _, cur := range s.cache.Sessions {
			if cur.CLI == s.trashTarget.CLI && cur.ID == s.trashTarget.ID {
				s.note = "trashing…"
				return s.bg.track(trashCmd(cur))
			}
		}
		s.note = "that session is no longer in the list; nothing trashed"
	case "n", "N", "esc":
		s.confirmTrash = false
	}
	return nil
}

// dropSession removes a trashed session from the cache so the list updates
// without waiting for a rescan.
func (s *sessionsScreen) dropSession(cli, id string) tea.Cmd {
	kept := s.cache.Sessions[:0]
	for _, sess := range s.cache.Sessions {
		if sess.CLI == cli && sess.ID == id {
			continue
		}
		kept = append(kept, sess)
	}
	s.cache.Sessions = kept
	save := s.saveCmd()
	s.rebuild()
	return save
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%dB", n)
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/stats"
)

// costsCmd prices every session off the paint path. On a warm usage cache
// this is a few hundred milliseconds over ~4,000 records; the list is
// already on screen by the time it lands.
func (s *sessionsScreen) costsCmd() tea.Cmd {
	s.costsReq++
	gen := s.costsReq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		byKey, err := stats.CostBySession(ctx)
		if err != nil {
			return costsMsg{err: err, gen: gen}
		}
		return costsMsg{costs: byKey, gen: gen}
	}
}

type costsMsg struct {
	costs map[string]float64
	err   error
	gen   int
}

// uiStateCmd restores the choices that survive a restart: what the "new
// chat" row is set to. The read touches disk, so it stays off the startup path.
func uiStateCmd() tea.Cmd {
	return func() tea.Msg {
		st, err := config.ReadUIState()
		return uiStateMsg{cli: st.NewChatBackend, lastHandoff: st.LastHandoffTarget, err: err}
	}
}

type uiStateMsg struct {
	cli         string
	lastHandoff string
	err         error
}

// saveUIStateCmd persists a choice. Writing from a command keeps the file I/O
// off Update, like every other write in this package.
func saveUIStateCmd(backend string) tea.Cmd {
	return func() tea.Msg {
		_ = config.UpdateUIState(func(st *config.UIState) { st.NewChatBackend = backend })
		return nil
	}
}

// listFork records where a fork came from and lists it before a scan finds it.
func (s *sessionsScreen) listFork(origin, fork adapter.Session) tea.Cmd {
	s.meta(fork).ForkedFrom = session.Key(origin)
	if s.cache.ByKey(session.Key(fork)) == nil {
		s.cache.Merge(fork.CLI, append(s.sessionsOf(fork.CLI), fork))
	}
	// A scan that read the directory before the fork was written drops it again.
	if s.scanning > 0 {
		s.rescanPending = true
	}
	s.rebuild()
	return s.saveCmd()
}

func (s *sessionsScreen) meta(sess adapter.Session) *session.SessionMeta {
	k := session.Key(sess)
	if s.cache.Meta[k] == nil {
		s.cache.Meta[k] = &session.SessionMeta{}
	}
	return s.cache.Meta[k]
}

// saveQueue writes cache snapshots strictly in the order they were taken.
type saveQueue struct {
	mu      sync.Mutex
	seq     uint64 // last sequence handed out; only touched from Update
	next    uint64 // next sequence to write
	pending map[uint64]*session.Cache
	failed  *session.Cache // last snapshot whose save failed; the next one carries its edits
}

// cacheSaveFailedMsg reports a pin, tag or trash mark that did not reach disk.
type cacheSaveFailedMsg struct{ err error }

// saveCmd persists the cache off Update through a detached snapshot, since the
// cache keeps changing under a goroutine. Each snapshot carries only the edits
// since the previous one, so none may be skipped and they must land in order
// (a pin then an unpin applied backwards leaves the pin): a snapshot whose
// predecessor has not run yet waits in the queue, and whichever command runs
// next writes every consecutive one it can.
func (s *sessionsScreen) saveCmd() tea.Cmd {
	if s.saves == nil {
		s.saves = &saveQueue{next: 1, pending: map[uint64]*session.Cache{}}
	}
	q := s.saves
	snap := s.cache.Detach()
	q.seq++
	seq := q.seq
	path := config.SessionCachePath()
	return s.bg.track(func() tea.Msg {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.pending[seq] = snap
		for {
			next, ok := q.pending[q.next]
			if !ok {
				return nil
			}
			delete(q.pending, q.next)
			q.next++
			if q.failed != nil {
				next.RebaseOnto(q.failed)
			}
			if err := next.Save(path); err != nil {
				q.failed = next
				if _, more := q.pending[q.next]; !more {
					return cacheSaveFailedMsg{err: err}
				}
				continue
			}
			q.failed = nil
		}
	})
}

func (s *sessionsScreen) toggleTag(tag string) tea.Cmd {
	tag = strings.TrimPrefix(tag, "#")
	if tag == "" {
		return nil
	}
	meta := s.meta(s.tagTarget)
	if i := slices.Index(meta.Tags, tag); i >= 0 {
		meta.Tags = slices.Delete(meta.Tags, i, i+1)
	} else {
		meta.Tags = append(meta.Tags, tag)
	}
	save := s.saveCmd()
	s.rebuild()
	return save
}

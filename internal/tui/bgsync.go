// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

// syncGrace is how long Run lets the startup sync finish writing; userGrace
// is how long it waits for a sync or apply the user started.
const syncGrace = 5 * time.Second

var userGrace = 60 * time.Second

// launchGrace is how long a launch into a new tab waits for the startup sync.
const launchGrace = 3 * time.Second

// stopGrace is how long a startup sync cancelled after its grace gets to stop.
const stopGrace = 2 * time.Second

// syncLimit bounds a user-started sync, so a held lock cannot hang it.
const syncLimit = 2 * time.Minute

// bgSync counts the vendor writes in flight, so Run can let them finish
// before the process exits or execs: killed mid-write they left half-written
// temp files behind. A nil bgSync tracks nothing.
type bgSync struct {
	mu      sync.Mutex
	leaving bool
	n, user int
	idle    chan struct{}
	// ctx is the startup sync's, cancelled when its grace is over.
	ctx    context.Context
	cancel context.CancelFunc
	// fresh is the sync before a launch: the TUI may have been open for hours.
	fresh func(note func(string))
}

func (b *bgSync) context() context.Context {
	if b == nil {
		return context.Background()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx == nil {
		b.ctx, b.cancel = context.WithCancel(context.Background())
	}
	return b.ctx
}

// begin reports whether the startup sync may start; none starts once Run is leaving.
func (b *bgSync) begin() bool { return b.start(false) }

// beginUser is begin for a write the user started.
func (b *bgSync) beginUser() bool { return b.start(true) }

func (b *bgSync) start(user bool) bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.leaving {
		return false
	}
	if b.n == 0 {
		b.idle = make(chan struct{})
	}
	b.n++
	if user {
		b.user++
	}
	return true
}

func (b *bgSync) end() { b.finish(false) }

func (b *bgSync) endUser() { b.finish(true) }

func (b *bgSync) finish(user bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n--
	if user {
		b.user--
	}
	if b.n == 0 {
		close(b.idle)
		b.idle = nil
	}
}

// track runs cmd as a user-started write that Run waits for; a nil result
// means Run is already leaving.
func (b *bgSync) track(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		if !b.beginUser() {
			return nil
		}
		defer b.endUser()
		return cmd()
	}
}

// settled runs cmd once no write is in flight and a sync has run, so what it
// launches starts on the current config. It waits at most launchGrace for the writes.
func (b *bgSync) settled(cmd tea.Cmd) tea.Cmd {
	if b == nil {
		return cmd
	}
	return func() tea.Msg {
		b.mu.Lock()
		idle := b.idle
		b.mu.Unlock()
		if idle != nil {
			select {
			case <-idle:
			case <-time.After(launchGrace):
			}
		}
		if b.fresh != nil && b.begin() {
			b.fresh(func(string) {})
			b.end()
		}
		return cmd()
	}
}

// wait blocks until every write ends or its grace passes (timeout for the
// startup sync, userGrace when the user started one), calling waiting with
// the grace only when it has to block.
func (b *bgSync) wait(timeout time.Duration, waiting func(time.Duration)) {
	b.mu.Lock()
	b.leaving = true
	idle := b.idle
	if b.user > 0 {
		timeout = userGrace
	}
	b.mu.Unlock()
	if idle == nil {
		return
	}
	select {
	case <-idle:
		return
	default:
	}
	waiting(timeout)
	select {
	case <-idle:
		return
	case <-time.After(timeout):
	}
	b.mu.Lock()
	cancel := b.cancel
	b.mu.Unlock()
	if cancel == nil {
		return
	}
	// Told to stop, the sync ends between two CLIs; the exec would kill it mid-write.
	cancel()
	select {
	case <-idle:
	case <-time.After(stopGrace):
	}
}

type syncState int

const (
	syncUnknown syncState = iota
	syncOK
	syncPending
	syncErrored
	syncOff
)

// syncGlyph renders the header note for the current sync state: green when
// the store and every CLI agree, yellow when adoptions wait on a decision,
// red when the last sync errored.
func (r *root) syncGlyph() string {
	switch r.syncState {
	case syncOK:
		return r.theme.Good.Render("● sync")
	case syncPending:
		return r.theme.Warn.Render("● sync pending")
	case syncErrored:
		return r.theme.Err.Render("● sync error")
	case syncOff:
		return r.theme.Err.Render("● " + r.syncOffReason)
	}
	return ""
}

// autoSyncCmd reconciles the store with every CLI in the background at
// startup, when the manifest allows it. Two-way unless the manifest says
// one_way, in which case found items wait in the Manage screen for a keypress.
func autoSyncCmd(reg adapter.Registry, bg *bgSync) tea.Cmd {
	return func() tea.Msg {
		if !bg.begin() {
			return nil
		}
		defer bg.end()
		res, err := syncer.Run(bg.context(), store.Default(), reg, syncer.Request{Trigger: syncer.Auto})
		if errors.Is(err, syncer.ErrManifest) {
			return autoSyncDoneMsg{err: fmt.Errorf("sync off: %w", err), off: true}
		}
		if err == nil && !res.Ran {
			return nil
		}
		// A background sync must never interrupt what you came to do — an
		// error becomes a red glyph, not a dialog.
		return autoSyncDoneMsg{report: res.SyncReport, err: err}
	}
}

type autoSyncDoneMsg struct {
	report store.SyncReport
	err    error
	// off means sync never ran (its manifest would not load), as opposed to
	// running and failing.
	off bool
}

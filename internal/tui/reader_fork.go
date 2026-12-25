// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/session"
)

// canFork reports whether the session's CLI can branch a conversation. The key
// is hidden entirely when it can't, rather than offered and then refused.
func (r *reader) canFork() bool {
	a, ok := adapter.ByID(r.sess.CLI)
	return ok && a.Capabilities().Fork && len(r.msgs) > 0
}

// noForkNote is the status line for `f` on a CLI whose adapter cannot fork.
func noForkNote(cli string) string {
	if cli == "claude" {
		return "claude can't fork: `claude -r` opening a swrm-written transcript is unverified"
	}
	return cli + "'s adapter can't fork"
}

// forkDoneMsg reports a completed fork.
type forkDoneMsg struct {
	origin    adapter.Session
	fork      adapter.Session
	err       error
	warning   string
	launchErr error
}

// forkCmd branches a conversation. It writes a file, so it never runs in Update.
// Without tab the fork is handed to Run to exec here.
func forkCmd(sess adapter.Session, anchor string, tab bool) tea.Cmd {
	return func() tea.Msg {
		a, ok := adapter.ByID(sess.CLI)
		if !ok {
			return forkDoneMsg{origin: sess, err: fmt.Errorf("no adapter for %s", sess.CLI)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		fork, err := a.Fork(ctx, sess, anchor)
		if err != nil {
			return forkDoneMsg{origin: sess, err: err}
		}
		spec, env, err := session.Resume(a, fork)
		if err != nil {
			return forkDoneMsg{origin: sess, fork: fork, err: err}
		}
		if !tab {
			return resumeMsg{cli: sess.CLI, env: env, spec: spec}
		}
		warning, launchErr := openTab(sess.CLI, account.SessionProfile(fork), spec, env)
		return forkDoneMsg{origin: sess, fork: fork, warning: warning, launchErr: launchErr}
	}
}

// forkAt is the message the fork question is about, -1 when a reload lost it.
// The cursor is not it: the wheel and a reload move that.
func (r *reader) forkAt() int {
	return slices.IndexFunc(r.msgs, func(m adapter.Message) bool { return m.Anchor == r.forkAnchor })
}

// forkPrompt names what forking will do, including how much is being left
// behind — "fork here" is meaningless without knowing where here is.
func (r *reader) forkPrompt(t *Theme, width int) string {
	total, at, speaker := len(r.msgs), r.forkAt()+1, ""
	if at > 0 {
		speaker = " (" + r.msgs[at-1].Speaker + ")"
	}
	return t.Warn.Render(clip(fmt.Sprintf(
		"[y/n] fork %s/%s at message %d of %d%s — %d dropped; original history is untouched; shares project files at %s",
		r.sess.CLI, clip(r.sess.ID, 12), at, total, speaker, total-at, onOneLine(r.sess.Cwd)), width))
}

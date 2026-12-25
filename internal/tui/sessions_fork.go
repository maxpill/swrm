// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/handoff"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/tablaunch"
	"github.com/maxpill/swrm/internal/terminaltab"
	"github.com/maxpill/swrm/internal/variant"
)

type forkListState struct {
	sess    adapter.Session
	msgs    []adapter.Message
	target  newChatTarget
	method  string
	seed    bool
	loading bool
	err     error
}

type forkListLoadedMsg struct {
	key    string
	msgs   []adapter.Message
	target newChatTarget
	method string
	seed   bool
	err    error
}

type forkListDoneMsg struct {
	origin    adapter.Session
	fork      adapter.Session
	seeded    bool
	err       error
	warning   string
	launchErr error
}

type tabLaunchDoneMsg struct {
	cli     string
	spec    process.Spec
	env     []string
	err     error
	warning string
	written bool // a handoff session exists even though the tab did not open
}

func (s *sessionsScreen) startListFork(sess adapter.Session) tea.Cmd {
	a, ok := adapter.ByID(sess.CLI)
	if !ok || !listForkMethodFor(a, sess) {
		s.note = sess.CLI + " cannot be forked from the session list"
		return nil
	}
	s.forkList = &forkListState{sess: sess, loading: true}
	return tea.Batch(s.spin.Tick, forkListLoadCmd(sess))
}

func forkListLoadCmd(sess adapter.Session) tea.Cmd {
	return func() tea.Msg {
		a, ok := adapter.ByID(sess.CLI)
		if !ok {
			return forkListLoadedMsg{key: session.Key(sess), err: fmt.Errorf("no adapter for %s", sess.CLI)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		msgs, err := a.Messages(ctx, sess)
		if err != nil {
			return forkListLoadedMsg{key: session.Key(sess), err: err}
		}
		target, err := forkLaunchTarget(sess)
		if err != nil {
			return forkListLoadedMsg{key: session.Key(sess), err: err}
		}
		seed, method := forkStrategy(a, sess, target)
		return forkListLoadedMsg{key: session.Key(sess), msgs: msgs, target: target, method: method, seed: seed}
	}
}

func listForkMethodFor(a adapter.Adapter, sess adapter.Session) bool {
	if a.Info().ID == "claude" || a.Info().ID == "codex" {
		_, ok := a.(adapter.Forker)
		return ok
	}
	if a.Info().ID == "antigravity" {
		return true
	}
	return a.Capabilities().Fork
}

func forkLaunchTarget(sess adapter.Session) (newChatTarget, error) {
	if sess.CLI != "claude" && sess.CLI != "codex" && sess.CLI != "opencode" && sess.CLI != "antigravity" && sess.CLI != "cursor" {
		return newChatTarget{cli: sess.CLI}, nil
	}
	store, err := variant.Load()
	if err != nil {
		return newChatTarget{}, err
	}
	var v *variant.Variant
	if sess.Account != "" {
		var ok bool
		v, ok = store.Find(sess.CLI, sess.Account)
		if !ok {
			return newChatTarget{}, fmt.Errorf("session belongs to %s@%s, which is no longer configured", sess.CLI, sess.Account)
		}
	} else {
		v, err = store.Resolve(sess.CLI, "", sess.Cwd)
		if err != nil {
			return newChatTarget{}, err
		}
	}
	env, err := variantEnv(v)
	if err != nil {
		return newChatTarget{}, err
	}
	return newChatTarget{cli: sess.CLI, variant: v.Name, env: env}, nil
}

func forkStrategy(a adapter.Adapter, sess adapter.Session, target newChatTarget) (seed bool, method string) {
	if sess.CLI == "antigravity" {
		return true, "text seed within the handoff budget; Antigravity internal state is not copied"
	}
	if sess.Account != "" || target.variant != "" && target.variant != "standard" {
		return true, "text seed within the handoff budget for the selected account or provider"
	}
	if sess.CLI == "claude" {
		return false, "Claude Code native --fork-session"
	}
	if sess.CLI == "codex" {
		return false, "Codex native fork"
	}
	if a.Capabilities().Fork {
		return false, "adapter fork at the last complete turn"
	}
	return true, "text seed within the handoff budget"
}

func lastCompleteAnchor(msgs []adapter.Message) (string, int) {
	lastUser := -1
	anchor, turn := "", -1
	for i, msg := range msgs {
		if msg.Speaker == "You" {
			lastUser = i
			continue
		}
		if lastUser >= 0 && msg.Anchor != "" {
			anchor, turn = msg.Anchor, i+1
		}
	}
	return anchor, turn
}

func (s *sessionsScreen) updateForkList(msg tea.KeyMsg) tea.Cmd {
	if s.forkList.loading {
		if msg.String() == "esc" {
			s.forkList = nil
		}
		return nil
	}
	if s.forkList.err != nil {
		if msg.String() == "esc" {
			s.forkList = nil
		}
		return nil
	}
	switch msg.String() {
	case "y", "Y":
		f := *s.forkList
		s.forkList = nil
		s.note = "forking in a new tab…"
		if !s.newTab {
			s.note = "forking…"
		}
		return s.bg.settled(s.bg.track(forkListCmd(f.sess, f.msgs, f.target, s.workDir, f.seed, s.newTab)))
	case "n", "N", "esc":
		s.forkList = nil
	}
	return nil
}

// forkListCmd forks sess and opens the fork in a new tab, or without tab
// hands it to Run to exec here. A seed whose folder is gone goes to dir.
func forkListCmd(sess adapter.Session, msgs []adapter.Message, target newChatTarget, dir string, seed, tab bool) tea.Cmd {
	return func() tea.Msg {
		a, ok := adapter.ByID(sess.CLI)
		if !ok {
			return forkListDoneMsg{origin: sess, err: fmt.Errorf("no adapter for %s", sess.CLI)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if seed {
			res, err := handoff.Run(ctx, handoff.Request{
				Session: sess, Dir: dir, Source: a.Info().DisplayName, Msgs: msgs,
				Target: handoff.Target{CLI: target.cli, Variant: target.variant, Env: target.env},
				Now:    time.Now(),
			})
			if err != nil {
				return forkListDoneMsg{origin: sess, err: err}
			}
			if !tab {
				return resumeMsg{cli: target.cli, env: res.Env, spec: res.Spec, undo: func() { unseed(res, target.cli) }}
			}
			warning, launchErr := openTab(target.cli, target.variant, res.Spec, res.Env)
			undoSeedIfBlocked(res, target.cli, launchErr)
			return forkListDoneMsg{origin: sess, seeded: true, warning: warning, launchErr: launchErr}
		}
		if sess.CLI == "claude" || sess.CLI == "codex" {
			forker, ok := a.(adapter.Forker)
			if !ok {
				return forkListDoneMsg{origin: sess, err: adapter.ErrNotSupported}
			}
			spec, err := forker.ForkCommand(sess)
			if err != nil {
				return forkListDoneMsg{origin: sess, err: err}
			}
			env, err := account.SessionEnv(sess)
			if err != nil {
				return forkListDoneMsg{origin: sess, err: err}
			}
			if !tab {
				return resumeMsg{cli: sess.CLI, env: env, spec: spec}
			}
			warning, launchErr := openTab(sess.CLI, account.SessionProfile(sess), spec, env)
			return forkListDoneMsg{origin: sess, warning: warning, launchErr: launchErr}
		}
		anchor, _ := lastCompleteAnchor(msgs)
		if anchor == "" {
			return forkListDoneMsg{origin: sess, err: fmt.Errorf("no complete turn to fork")}
		}
		fork, err := a.Fork(ctx, sess, anchor)
		if err != nil {
			return forkListDoneMsg{origin: sess, err: err}
		}
		spec, env, err := session.Resume(a, fork)
		if err != nil {
			return forkListDoneMsg{origin: sess, fork: fork, err: err}
		}
		if !tab {
			return resumeMsg{cli: sess.CLI, env: env, spec: spec}
		}
		warning, launchErr := openTab(sess.CLI, account.SessionProfile(fork), spec, env)
		return forkListDoneMsg{origin: sess, fork: fork, warning: warning, launchErr: launchErr}
	}
}

// tabsSupported reports whether this terminal takes a new tab; read once per screen.
var tabsSupported = terminaltab.SupportedHere

// openTab is the outside world; tests replace it.
var openTab = tablaunch.Open

func (f *forkListState) prompt(t *Theme, width int) string {
	if f.loading {
		return t.Dim.Render("reading the conversation before fork…  [esc cancel]")
	}
	if f.err != nil {
		return t.Err.Render(f.err.Error()) + t.Dim.Render("  [esc close]")
	}
	shared := onOneLine(f.sess.Cwd)
	if shared == "" {
		shared = "the current project directory"
	}
	return t.Warn.Render(clip(fmt.Sprintf("[y/n] fork %s · %s · shares project files at %s · conversation history separates", f.sess.CLI, f.method, shared), width))
}

func forkKeys() []key.Binding {
	return []key.Binding{key.NewBinding(key.WithKeys("y"), key.WithHelp("y/n", "fork")), key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))}
}

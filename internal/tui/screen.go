// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
)

// ScreenID identifies a top-level screen. The order is the tab order and the
// 1..N number-key order.
type ScreenID int

const (
	ScreenSessions ScreenID = iota
	ScreenStats
	ScreenManage
	ScreenSync
	ScreenLoop
	screenCount
)

func (s ScreenID) Title() string {
	switch s {
	case ScreenSessions:
		return "sessions"
	case ScreenStats:
		return "stats"
	case ScreenManage:
		return "manage"
	case ScreenSync:
		return "sync"
	case ScreenLoop:
		return "loop"
	}
	return ""
}

// Frame is the drawing context handed to a screen each paint: the space it
// owns and the theme to draw with.
type Frame struct {
	Width  int // full terminal width
	Height int // rows available to the screen body, header and status excluded
	T      *Theme
}

// Screen is one top-level view. Screens own their state and never do
// synchronous I/O — see the iron rule in tui.go.
type Screen interface {
	ID() ScreenID
	Init() tea.Cmd
	Update(tea.Msg) (Screen, tea.Cmd)
	View(Frame) string

	// Keys are the screen's bindings, shown in the footer and the help
	// overlay. Global keys are added by the root.
	Keys() []key.Binding

	// Capturing reports that a text input has focus, so the root must not
	// steal plain keystrokes for its global shortcuts. Without this, typing
	// "q" into a filter would quit.
	Capturing() bool

	// Status is the short left-hand status-bar note ("scanning…", "12
	// results"). Empty for nothing.
	Status() string
}

// headed is a screen that has something open which names itself where the tabs
// would be. The header is headerHeight lines; blank keeps the tabs.
type headed interface{ Header(width int) string }

// Messages screens send to the root.
type (
	// gotoScreenMsg switches the active screen.
	gotoScreenMsg struct{ id ScreenID }
	// resumeMsg quits the TUI so main can exec the CLI in swrm's place.
	resumeMsg struct {
		cli  string
		env  []string
		spec process.Spec
		note string // printed once the TUI is gone
		undo func() // takes back what the launch wrote when a guard blocks it
	}
	// resumeFailedMsg reports a session that cannot be reopened as recorded.
	resumeFailedMsg struct{ err error }
)

// resumeCmd plans a resume off the event loop: it stats the session's
// directory and reads the account store.
func resumeCmd(a adapter.Adapter, sess adapter.Session) tea.Cmd {
	return func() tea.Msg {
		spec, env, err := session.Resume(a, sess)
		if err != nil {
			return resumeFailedMsg{err: err}
		}
		return resumeMsg{cli: sess.CLI, env: env, spec: spec}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

func TestWheelDoesNotScrollTheReaderBehindAModal(t *testing.T) {
	for name, open := range map[string]func(*sessionsScreen){
		"handoff":   func(s *sessionsScreen) { s.handoff = &handoffState{} },
		"fork list": func(s *sessionsScreen) { s.forkList = &forkListState{} },
	} {
		t.Run(name, func(t *testing.T) {
			s := openTestReader(t, longReaderMessages())
			s.reader.vp.GotoTop()
			open(s)
			s.Update(wheelDown)
			if s.reader.vp.YOffset != 0 {
				t.Fatalf("the wheel scrolled the hidden reader to %d", s.reader.vp.YOffset)
			}
		})
	}
}

func TestWheelScrollsTheHandoffPreviewOverTheReader(t *testing.T) {
	s := openTestReader(t, longReaderMessages())
	s.reader.vp.GotoTop()
	full := viewport.New(20, 3)
	full.SetContent(strings.Repeat("line\n", 50))
	s.handoff = &handoffState{full: &full}
	s.Update(wheelDown)
	if full.YOffset == 0 || s.reader.vp.YOffset != 0 {
		t.Fatalf("preview offset %d, reader offset %d", full.YOffset, s.reader.vp.YOffset)
	}
}

func readerRoot(t *testing.T) (*root, *sessionsScreen) {
	t.Helper()
	s := openTestReader(t, readerFixtureMessages())
	r := newTestRoot(t)
	r.screens[ScreenSessions] = s
	return r, s
}

func TestReaderOverlayCapturesKeys(t *testing.T) {
	r, s := readerRoot(t)
	if !s.Capturing() {
		t.Fatal("reader open but Capturing() is false, so root takes q/tab/1-4")
	}
	press(t, r, "tab")
	press(t, r, "3")
	if r.active != ScreenSessions {
		t.Errorf("a screen key left the sessions screen under the reader: %v", r.active)
	}
	press(t, r, "ctrl+right")
	if r.active == ScreenSessions {
		t.Error("ctrl+right must still leave a capturing screen")
	}
}

func TestReaderClosesOnQAndEsc(t *testing.T) {
	for _, k := range []string{"q", "esc"} {
		r, s := readerRoot(t)
		if _, ok := press(t, r, k).(tea.QuitMsg); ok {
			t.Errorf("%s quit swrm instead of closing the reader", k)
		}
		if s.reader != nil {
			t.Errorf("%s did not close the reader", k)
		}
	}
}

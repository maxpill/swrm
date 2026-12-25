// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/exp/golden"

	"github.com/maxpill/swrm/internal/adapter"
)

func fixtureLive() []adapter.LiveSession {
	return []adapter.LiveSession{
		{CLI: "claude", ID: "ddd", State: adapter.LiveWaiting, Reason: "input needed", Since: fixtureTime.Add(-2 * time.Minute), TTY: "/dev/ttys001"},
		{CLI: "codex", ID: "bbb", State: adapter.LiveWorking, Since: fixtureTime.Add(-40 * time.Second)},
		{CLI: "opencode", ID: "ccc", State: adapter.LiveIdle, Since: fixtureTime.Add(-3 * time.Hour)},
	}
}

func liveSessions(t *testing.T) *sessionsScreen {
	t.Helper()
	s := newTestSessions(t)
	s.applyLive(liveMsg{sessions: fixtureLive()})
	return s
}

func TestGoldenSessionsActive(t *testing.T) {
	for _, w := range []int{80, 120, 178, 200} {
		t.Run(strconv.Itoa(w), func(t *testing.T) {
			golden.RequireEqual(t, []byte(liveSessions(t).View(frameOf(w))))
		})
	}
}

func TestActiveLeadsAndTheCursorStaysOnItsSession(t *testing.T) {
	s := newTestSessions(t)
	for i, r := range s.rows {
		if r.session.ID == "aaa" {
			s.cursor = i
		}
	}
	s.applyLive(liveMsg{sessions: fixtureLive()})
	var ids []string
	for _, r := range sessionRows(s) {
		ids = append(ids, r.session.ID)
	}
	if got := strings.Join(ids, ","); got != "ddd,bbb,ccc,aaa,eee" {
		t.Errorf("rows = %s", got)
	}
	if cur, _ := s.selected(); cur.ID != "aaa" {
		t.Errorf("cursor moved to %s", cur.ID)
	}
	s.applyLive(liveMsg{err: errors.New("ps")})
	if len(s.live) != 3 {
		t.Error("a failed read dropped the running sessions")
	}
}

func TestEnterOnARunningSessionGoesToItsTab(t *testing.T) {
	s := liveSessions(t)
	old := focusTab
	t.Cleanup(func() { focusTab = old })
	var went string
	focusTab = func(tty string) error { went = tty; return nil }
	sess := s.cache.Sessions[3] // claude/ddd
	a := fakeResumeAdapter{}
	msg := s.resumeSession(a, sess)()
	if s.Update(msg); went != "/dev/ttys001" || s.resuming {
		t.Fatalf("went to %q, resuming %v", went, s.resuming)
	}
	focusTab = func(string) error { return errors.New("no tab") }
	s.Update(s.resumeSession(a, sess)())
	if !strings.Contains(s.note, "enter again") || s.resuming {
		t.Fatalf("note = %q", s.note)
	}
	if s.resumeSession(a, sess); !s.resuming {
		t.Error("the second enter must resume")
	}
}

func TestLiveReadRepeats(t *testing.T) {
	s := newTestSessions(t)
	if cmd := s.applyLive(liveMsg{}); cmd == nil {
		t.Error("the next read was not scheduled")
	}
}

func TestARaceSessionIsNamedAfterItsRace(t *testing.T) {
	s := &sessionsScreen{home: "/u", raceDir: "/u/.config/swrm/race"}
	for cwd, want := range map[string]string{"/u/.config/swrm/race/fix-login/claude": "race fix-login", "/u/work/app": "app", "/u": "~"} {
		if got := s.projectOf(cwd); got != want {
			t.Errorf("projectOf(%s) = %q, want %q", cwd, got, want)
		}
	}
}

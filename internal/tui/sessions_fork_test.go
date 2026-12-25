// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
)

func TestAForkIsListedOnceAndSurvivesARunningScan(t *testing.T) {
	origin := fixtureSessions()[1]
	fork := adapter.Session{CLI: "codex", ID: "fork1", Title: "f", SourcePath: "/w/f.jsonl", LastActiveAt: fixtureTime}
	for name, msg := range map[string]tea.Msg{
		"reader": forkDoneMsg{origin: origin, fork: fork},
		"list":   forkListDoneMsg{origin: origin, fork: fork},
	} {
		s := newTestSessions(t)
		s.cache.Merge("codex", append(s.sessionsOf("codex"), fork))
		s.Update(msg)
		n := 0
		for _, x := range s.cache.Sessions {
			if x.ID == fork.ID {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: a fork the scan already found is listed %d times", name, n)
		}
		if got := s.cache.Meta["codex/fork1"]; got == nil || got.ForkedFrom != session.Key(origin) {
			t.Errorf("%s: its origin is not recorded: %+v", name, got)
		}

		s = newTestSessions(t)
		s.scanning = 1
		if s.Update(msg); !s.rescanPending {
			t.Errorf("%s: the scan under way may predate the fork, and nothing rescans after it", name)
		}
	}
}

// Whatever message the question names is the one y forks.
func TestForkQuestionKeepsItsMessage(t *testing.T) {
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	forked := ""
	adapter.Register(anchorForkAdapter{at: &forked})
	ask := func() (*sessionsScreen, func() string) {
		s := openTestReader(t, longReaderMessages())
		s.reader.sess.CLI = "fakefork"
		s.Update(keyMsg("G"))
		keysTo(s, "[", "[", "f")
		return s, func() string { return ansi.Strip(s.reader.forkPrompt(s.t, 200)) }
	}

	s, question := ask()
	want := question()
	if !strings.Contains(want, "message 28 of 30") {
		t.Fatalf("question = %q", want)
	}
	for range 8 {
		s.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	}
	if s.reader.cursorMsg == 27 || question() != want {
		t.Errorf("after the wheel (cursor %d) it asks %q, want %q", s.reader.cursorMsg, question(), want)
	}
	if drain(s.updateReader(keyMsg("y"))); forked != s.reader.msgs[27].Anchor {
		t.Errorf("y forked at %q, want %q", forked, s.reader.msgs[27].Anchor)
	}

	s, question = ask()
	anchor := s.reader.msgs[27].Anchor
	s.Update(s.reader.loaded(slices.Delete(slices.Clone(s.reader.msgs), 2, 3), nil)())
	if !strings.Contains(question(), "message 27 of 29") {
		t.Errorf("after a reload it asks %q", question())
	}
	if drain(s.updateReader(keyMsg("y"))); forked != anchor {
		t.Errorf("after a reload y forked at %q, want %q", forked, anchor)
	}

	s, _ = ask()
	s.Update(s.reader.loaded(slices.Delete(slices.Clone(s.reader.msgs), 27, 28), nil)())
	if s.reader.confirmFork || !strings.Contains(s.reader.note, "gone") {
		t.Errorf("still asking about a message that is gone; note %q", s.reader.note)
	}
}

type anchorForkAdapter struct {
	fakeForkAdapter
	at *string
}

func (a anchorForkAdapter) Fork(_ context.Context, _ adapter.Session, anchor string) (adapter.Session, error) {
	*a.at = anchor
	return adapter.Session{}, errors.New("recorded")
}

func TestReaderForkPromptLeadsWithTheAnswerAndFitsThePane(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	r.sess.Cwd = "/Users/someone/Desktop/Projects/" + strings.Repeat("deep/", 12)
	out := ansi.Strip(r.forkPrompt(s.t, 60))
	if !strings.HasPrefix(out, "[y/n]") || ansi.StringWidth(out) > 60 {
		t.Fatalf("prompt = %q (%d cols)", out, ansi.StringWidth(out))
	}
}

func TestForkListPromptIsClipped(t *testing.T) {
	f := &forkListState{sess: adapter.Session{CLI: "claude", Cwd: strings.Repeat("/very/long/dir", 12)}, method: "adapter fork"}
	if w := ansi.StringWidth(f.prompt(NewTheme(), 80)); w > 80 {
		t.Fatalf("prompt is %d columns, want <= 80", w)
	}
	if !strings.HasPrefix(ansi.Strip(f.prompt(NewTheme(), 80)), "[y/n]") {
		t.Fatal("the [y/n] hint must survive clipping")
	}
}

// noTabs makes s a screen in a terminal with no new tabs, failing the test if
// one is opened anyway.
func noTabs(t *testing.T, s *sessionsScreen) {
	t.Helper()
	s.newTab = false
	previousOpenTab := openTab
	openTab = func(string, string, process.Spec, []string) (string, error) {
		t.Error("a tab was opened in a terminal that has none")
		return "", nil
	}
	t.Cleanup(func() { openTab = previousOpenTab })
}

// Where no tab can be opened, f continues in place: the TUI exits and the
// fork's resume runs here, the way enter resumes.
func TestListForkWithoutTabsExecsTheForkHere(t *testing.T) {
	r := newTestRoot(t)
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	adapter.Register(fakeForkAdapter{})
	s := r.screens[ScreenSessions].(*sessionsScreen)
	noTabs(t, s)
	project := t.TempDir()
	s.cache.Sessions = []adapter.Session{{CLI: "fakefork", ID: "source", Title: "branch me", Cwd: project}}
	s.rebuild()
	press(t, r, "j")
	r.Update(press(t, r, "f"))
	if strings.Contains(s.View(frameOf(400)), "new tab") || slices.ContainsFunc(s.Keys(), func(k key.Binding) bool { return strings.Contains(k.Help().Desc, "new tab") }) {
		t.Error("the fork question promises a new tab")
	}
	msg, ok := press(t, r, "y").(resumeMsg)
	if !ok {
		t.Fatalf("y returned %#v, want a resume", msg)
	}
	if strings.Contains(s.note, "new tab") {
		t.Errorf("note = %q", s.note)
	}
	if _, cmd := r.Update(msg); cmd == nil || r.resume == nil || !slices.Equal(r.resume.Args, []string{"-r", "source-fork"}) || r.resume.Dir != project {
		t.Fatalf("exec = %+v, want the fork's resume", r.resume)
	}
}

func TestNativeForksWithoutTabsExecHere(t *testing.T) {
	previousAdapters := slices.Clone(adapter.All())
	adapter.Reset([]adapter.Adapter{fakeCodexForkAdapter{}})
	t.Cleanup(func() { adapter.Reset(previousAdapters) })
	s := &sessionsScreen{}
	noTabs(t, s)
	sess := adapter.Session{CLI: "codex", ID: "s", Cwd: t.TempDir()}
	msg, ok := forkListCmd(sess, nil, newChatTarget{cli: "codex"}, "", false, false)().(resumeMsg)
	if !ok || msg.cli != "codex" || !slices.Equal(msg.spec.Args, []string{"fork", "s"}) {
		t.Fatalf("list fork = %#v", msg)
	}
	read, ok := forkCmd(sess, "a1", false)().(resumeMsg)
	if !ok || !slices.Equal(read.spec.Args, []string{"-r", "s-fork"}) {
		t.Fatalf("reader fork = %#v", read)
	}
}

// c writes the handoff and execs its launch here when no tab can be opened.
func TestHandoffWithoutTabsExecsTheTargetHere(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "hand me off", Cwd: "/tmp"})
	noTabs(t, s)
	s.handoff.selectTarget("fakedrv2")
	msg, ok := press(t, r, "enter").(resumeMsg)
	if !ok || msg.cli != "fakedrv2" || len(msg.spec.Args) != 1 || !strings.Contains(msg.spec.Args[0], "Handoff from fake: hand me off") {
		t.Fatalf("enter returned %#v, want the target's launch", msg)
	}
	r.Update(msg)
	if r.resume == nil || r.resumeCLI != "fakedrv2" {
		t.Fatal("the TUI does not exec the handoff")
	}
}

// A seeded list fork (always the case for agy) of a session whose folder is
// gone continues where swrm was started, as c does.
func TestListForkSeedContinuesInTheStartupFolder(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.workDir = t.TempDir()
	sess := adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: filepath.Join(t.TempDir(), "gone")}
	msgs, _ := fakeResumeAdapter{}.Messages(context.Background(), sess)
	s.forkList = &forkListState{sess: sess, msgs: msgs, target: newChatTarget{cli: "fakedrv2"}, seed: true}
	msg, ok := press(t, r, "y").(forkListDoneMsg)
	if !ok || msg.err != nil || msg.launchErr != nil || !msg.seeded {
		t.Fatalf("y = %#v, want the seed launched from the startup folder", msg)
	}
}

func TestForkLandingAfterReaderClosedDoesNotResume(t *testing.T) {
	s := newTestSessions(t)
	origin := s.cache.Sessions[0]
	fork := origin
	fork.ID = "fork1"
	_, cmd := s.Update(forkDoneMsg{origin: origin, fork: fork})
	if msg := drain(cmd); msg != nil {
		if _, isResume := msg.(resumeMsg); isResume {
			t.Error("a fork resumed after the reader had closed")
		}
	}
}

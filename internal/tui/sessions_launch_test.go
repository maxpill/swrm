// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// A keychain lookup can hold a launch for seconds. The screen says so, and a
// second enter does not start a second launch racing the first.
func TestEnterWhileAResumeIsPendingIsIgnored(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{{CLI: "fakeresume", ID: "zzz", Title: "resume me", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	if _, cmd := r.Update(keyMsg("enter")); cmd == nil {
		t.Fatal("enter did not start the resume")
	}
	if !strings.Contains(ansi.Strip(s.Status()), "resuming") {
		t.Errorf("status = %q, want it to say a resume is under way", ansi.Strip(s.Status()))
	}
	if _, cmd := r.Update(keyMsg("enter")); cmd != nil {
		t.Error("a second enter started a second resume")
	}
	r.Update(resumeFailedMsg{err: errors.New("no such dir")})
	if _, cmd := r.Update(keyMsg("enter")); cmd == nil {
		t.Error("enter stayed dead after the resume failed")
	}
}

func TestReaderEnterWhileAResumeIsPendingIsIgnored(t *testing.T) {
	registerFakeAdapter()
	s := openTestReader(t, readerFixtureMessages())
	s.reader.sess.CLI = "fakeresume"
	if _, cmd := s.Update(keyMsg("enter")); cmd == nil {
		t.Fatal("enter did not start the resume")
	}
	if !strings.Contains(ansi.Strip(s.reader.status()), "resuming") {
		t.Errorf("reader status = %q", ansi.Strip(s.reader.status()))
	}
	if _, cmd := s.Update(keyMsg("enter")); cmd != nil {
		t.Error("a second enter started a second resume")
	}
}

func TestTabLaunchResultReachesTheReader(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.setNote("handing off…")
	s.Update(tabLaunchDoneMsg{cli: "codex"})
	if s.reader.note != "codex opened in a new tab" {
		t.Errorf("reader note = %q", s.reader.note)
	}
}

// captureTabProfile records the profile each new tab is opened as.
func captureTabProfile(t *testing.T) *[]string {
	t.Helper()
	previousOpenTab := openTab
	var got []string
	openTab = func(_, profile string, _ process.Spec, _ []string) (string, error) {
		got = append(got, profile)
		return "", nil
	}
	t.Cleanup(func() { openTab = previousOpenTab })
	return &got
}

// The manual command a failed tab prints names the profile, or a claude@work
// session resumes on the default account and is not found.
func TestTabLaunchesNameTheirProfile(t *testing.T) {
	previousAdapters := slices.Clone(adapter.All())
	adapter.Reset([]adapter.Adapter{fakeCodexForkAdapter{}})
	t.Cleanup(func() { adapter.Reset(previousAdapters) })
	got := captureTabProfile(t)
	sess := adapter.Session{CLI: "codex", ID: "s", Cwd: t.TempDir()}

	if msg, ok := forkCmd(sess, "a1", true)().(forkDoneMsg); !ok || msg.err != nil || msg.launchErr != nil {
		t.Fatalf("forkCmd = %#v", msg)
	}
	if msg, ok := forkListCmd(sess, nil, newChatTarget{cli: "codex"}, "", false, true)().(forkListDoneMsg); !ok || msg.err != nil || msg.launchErr != nil {
		t.Fatalf("forkListCmd = %#v", msg)
	}
	if want := []string{"standard", "standard"}; !slices.Equal(*got, want) {
		t.Errorf("profiles = %q, want %q", *got, want)
	}
}

func TestHandoffTabNamesTheTargetProfile(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "abc12345", Title: "x", Cwd: "/tmp"})
	got := captureTabProfile(t)
	s.handoff.selectTarget("fakeconv")
	if _, ok := press(t, r, "enter").(tabLaunchDoneMsg); !ok {
		t.Fatal("no tabLaunchDoneMsg")
	}
	if !slices.Equal(*got, []string{""}) {
		t.Errorf("profiles = %q, want the target's own (none)", *got)
	}
}

// A guard that blocks the exec takes back the session the handoff wrote.
func TestRootKeepsWhatAGuardBlockUndoes(t *testing.T) {
	r := newTestRoot(t)
	undone := false
	r.Update(resumeMsg{cli: "fakedrv2", spec: process.Spec{Cmd: "fake"}, undo: func() { undone = true }})
	if r.resumeUndo == nil {
		t.Fatal("the undo was dropped")
	}
	r.resumeUndo()
	if !undone {
		t.Error("the undo did not run")
	}
}

// A resume failure on Sessions must not clear the clis tab's busy flag, which guards the home sync.
func TestAFailedResumeLeavesTheCLIsTabBusy(t *testing.T) {
	r := newTestRoot(t)
	clis := r.screens[ScreenManage].(*manageScreen).clis
	clis.busy = "preparing claude@work…"
	r.Update(resumeFailedMsg{err: errors.New("binary no longer exists")})
	if clis.busy == "" || clis.err != "" {
		t.Errorf("busy = %q, err = %q; a failed resume reached the clis tab", clis.busy, clis.err)
	}
}

// The clis tab's open failing must not end a resume being planned on Sessions.
func TestAFailedOpenOnTheCLIsTabLeavesAResumeAlone(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)
	clis := r.screens[ScreenManage].(*manageScreen).clis
	s.resuming, clis.busy = true, "starting claude@work…"
	r.Update(cliOpenFailedMsg{err: errors.New("no profile claude@work")})
	if !s.resuming {
		t.Error("the clis tab's failure ended the resume")
	}
	if clis.busy != "" || clis.err == "" {
		t.Errorf("busy = %q, err = %q; want the failure shown on the clis tab", clis.busy, clis.err)
	}
}

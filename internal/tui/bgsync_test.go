// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/store"
)

func TestBackgroundSyncWaitLetsARunningSyncFinish(t *testing.T) {
	var b bgSync
	if !b.begin() {
		t.Fatal("a sync could not start")
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		b.end()
	}()
	said := 0
	start := time.Now()
	b.wait(5*time.Second, func(time.Duration) { said++ })
	if said != 1 {
		t.Errorf("waiting was announced %d times, want once", said)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > 2*time.Second {
		t.Errorf("wait took %s, want it to end with the sync", d)
	}
	if b.begin() {
		t.Error("a sync started after Run stopped waiting")
	}
}

func TestBackgroundSyncWaitIsSilentWithNoSync(t *testing.T) {
	var b bgSync
	b.wait(5*time.Second, func(time.Duration) { t.Error("announced a wait with no sync running") })
	var done bgSync
	done.begin()
	done.end()
	done.wait(5*time.Second, func(time.Duration) { t.Error("announced a wait for a sync that had finished") })
}

func TestBackgroundSyncWaitGivesUpAfterTheGrace(t *testing.T) {
	var b bgSync
	b.begin()
	start := time.Now()
	b.wait(50*time.Millisecond, func(time.Duration) {})
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("wait ignored its timeout: %s", d)
	}
}

// The startup sync registers itself, so Run can find it.
func TestAutoSyncRegistersWithTheWait(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	l := store.Default()
	m, err := store.LoadManifest(l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	on := true
	m.Sync.Auto = &on
	if err := m.Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	if m, err = store.LoadManifest(l.ManifestPath()); err != nil || !l.AutoSync(m) {
		t.Fatal("the fixture does not turn the startup sync on")
	}
	var b bgSync
	b.wait(time.Second, func(time.Duration) {})
	if msg := autoSyncCmd(adapter.Registry{}, &b)(); msg != nil {
		t.Errorf("a sync ran after Run stopped waiting: %#v", msg)
	}
}

func TestBackgroundSyncCountsOverlappingWrites(t *testing.T) {
	var b bgSync
	b.begin()
	if !b.beginUser() {
		t.Fatal("a user write could not start")
	}
	b.end()
	go func() {
		time.Sleep(100 * time.Millisecond)
		b.endUser()
	}()
	said := 0
	start := time.Now()
	b.wait(10*time.Millisecond, func(time.Duration) { said++ })
	if said != 1 || time.Since(start) < 100*time.Millisecond {
		t.Errorf("wait ended before the user's write: said %d, took %s", said, time.Since(start))
	}
}

func TestBackgroundSyncUserWriteGetsTheLongerGrace(t *testing.T) {
	old := userGrace
	userGrace = 300 * time.Millisecond
	defer func() { userGrace = old }()
	var b bgSync
	b.beginUser()
	var got time.Duration
	start := time.Now()
	b.wait(10*time.Millisecond, func(d time.Duration) { got = d })
	if got != userGrace || time.Since(start) < 250*time.Millisecond {
		t.Errorf("grace %s, took %s", got, time.Since(start))
	}
}

func TestTrackedWriteDoesNotStartOnceLeaving(t *testing.T) {
	var b bgSync
	b.wait(time.Millisecond, func(time.Duration) {})
	if msg := b.track(func() tea.Msg { t.Error("ran"); return nil })(); msg != nil {
		t.Errorf("got %#v", msg)
	}
}

func TestSyncScreensShareTheRootsWait(t *testing.T) {
	r := newRoot(Options{})
	if r.screens[ScreenManage].(*manageScreen).bg != r.bg || r.screens[ScreenSync].(*syncScreen).bg != r.bg {
		t.Fatal("a screen's sync is not tracked by the root's wait")
	}
}

// A form save waiting on the store lock (held here as the startup sync holds
// it) finishes before Run exits: untracked, the process left before the poll
// got the lock and servers.toml never got the server.
func TestAFormSaveWaitingOnTheLockFinishesBeforeExit(t *testing.T) {
	m := newTestManage(t)
	m.bg = &bgSync{}
	l := store.Default()
	unlock, err := filelock.Acquire(t.Context(), filepath.Join(l.Root, ".sync.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if !m.bg.begin() {
		t.Fatal("begin refused")
	}
	m.tab = tabMCP
	m.openNewForm()
	m.form.fields[0].input.SetValue("late")
	m.form.fields[1].input.SetValue("uvx")
	cmd := m.submitForm()
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	started := func() bool {
		m.bg.mu.Lock()
		defer m.bg.mu.Unlock()
		return m.bg.user > 0
	}
	for deadline := time.Now().Add(time.Second); !started() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	unlock()
	m.bg.end()
	m.bg.wait(time.Second, func(time.Duration) {})
	defs, err := l.LoadMCPDefs()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := defs.Servers["late"]; !ok {
		t.Error("Run's wait returned before the save reached servers.toml")
	}
	<-done
}

// Every write the TUI starts goes through bg, so none begins once Run is
// leaving and Run waits for those already running.
func TestNoTUIWriteStartsOnceRunIsLeaving(t *testing.T) {
	sess := adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"}
	r, s := handoffScreen(t, sess)
	r.bg.wait(0, func(time.Duration) { t.Error("nothing was running, yet wait blocked") })
	mustNotRun := func(what string, cmd tea.Cmd) {
		t.Helper()
		if msg := drain(cmd); msg != nil {
			if _, tick := msg.(spinner.TickMsg); !tick {
				t.Errorf("%s ran while Run was leaving: %#v", what, msg)
			}
		}
	}

	s.handoff.selectTarget("fakedrv2")
	mustNotRun("handoff", s.updateHandoff(keyMsg("enter")))
	s.handoff = nil
	s.confirmTrash, s.trashTarget = true, sess
	mustNotRun("trash", s.updateConfirmTrash(keyMsg("y")))
	s.cache.Sessions = append(s.cache.Sessions, adapter.Session{CLI: "fakeresume", ID: "other"})
	mustNotRun("cache save", s.saveCmd())

	m := r.screens[ScreenManage].(*manageScreen)
	m.tab = tabMCP
	m.openNewForm()
	m.form.fields[0].input.SetValue("x")
	m.form.fields[1].input.SetValue("uvx")
	mustNotRun("form save", m.submitForm())
	mustNotRun("remove", m.removeCmd(manageItem{name: "x"}))
	m.tab, m.items[tabSkills] = tabSkills, []manageItem{{name: "x"}}
	_, cmd := m.Update(keyMsg(" "))
	mustNotRun("toggle", cmd)
	_, cmd = m.Update(keyMsg("A"))
	mustNotRun("sync on launch", cmd)

	ran := false
	drain(m.clis.run("saving…", func() tea.Msg { ran = true; return nil }))
	if ran {
		t.Error("a clis tab write ran while Run was leaving")
	}
}

// A startup sync past its grace is cancelled and awaited, so an exec never kills it mid-write.
func TestAStartupSyncPastItsGraceIsCancelledAndAwaited(t *testing.T) {
	var b bgSync
	b.begin()
	ctx := b.context()
	var stopped atomic.Bool
	go func() {
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		stopped.Store(true)
		b.end()
	}()
	b.wait(100*time.Millisecond, func(time.Duration) {
		if ctx.Err() != nil {
			t.Error("cancelled before its grace was over")
		}
	})
	if !stopped.Load() {
		t.Error("wait returned before the cancelled sync stopped")
	}
}

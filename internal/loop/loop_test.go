// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/delegate"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/testenv"
	"github.com/maxpill/swrm/internal/variant"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

var start = time.Date(2026, 3, 2, 23, 0, 0, 0, time.UTC)

// call is one round the fake CLI was asked for.
type call struct {
	at   time.Time
	task delegate.Task
}

type world struct {
	*runner
	mu     sync.Mutex
	clock  time.Time
	calls  []call
	finish chan struct{}
}

func (w *world) time() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.clock
}

func (w *world) pass(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.clock = w.clock.Add(d)
}

// fake is a loop on a clock that only sleeping and rounds move. turn answers
// the nth call and says how long it took.
func fake(t *testing.T, l Loop, turn func(n int, task delegate.Task) (time.Duration, string, error)) *world {
	t.Helper()
	l.ID = strings.ReplaceAll(t.Name(), "/", "-")
	l.Prompt = "tidy up"
	if len(l.Agents) == 0 {
		l.Agents = []Agent{{Name: "antigravity", CLI: "antigravity", Profile: "standard", Dir: "/w"}}
	}
	if err := os.MkdirAll(dirOf(l.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirOf(l.ID)) })
	old, err := RoundsOf(l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLoop(l); err != nil {
		t.Fatal(err)
	}
	w := &world{clock: start, finish: make(chan struct{})}
	w.runner = newRunner(l, old, w.finish)
	w.now = w.time
	w.sleep = func(_ context.Context, d time.Duration, _ <-chan struct{}) { w.pass(d) }
	w.usage = func(context.Context, *variant.Variant, bool) account.Usage { return account.Usage{} }
	w.run = func(_ context.Context, task delegate.Task, _ func(string), on func(adapter.TaskEvent)) (delegate.Result, error) {
		w.mu.Lock()
		w.calls = append(w.calls, call{w.clock, task})
		n := len(w.calls)
		w.mu.Unlock()
		id := fmt.Sprintf("s%d", n)
		on(adapter.TaskEvent{SessionID: id})
		took, answer, err := turn(n, task)
		on(adapter.TaskEvent{Text: answer})
		w.pass(took)
		return delegate.Result{CLI: task.CLI, Variant: task.Variant, SessionID: id, Text: answer}, err
	}
	return w
}

func good(int, delegate.Task) (time.Duration, string, error) { return 10 * time.Minute, "ok", nil }

func (w *world) gaps() []time.Duration {
	var out []time.Duration
	for i := 1; i < len(w.calls); i++ {
		out = append(out, w.calls[i].at.Sub(w.calls[i-1].at))
	}
	return out
}

func (w *world) agentNow(t *testing.T) AgentStatus {
	t.Helper()
	var s Status
	if err := readJSON(filepath.Join(dirOf(w.loop.ID), "status.json"), &s); err != nil {
		t.Fatal(err)
	}
	if s.Ended.IsZero() {
		t.Error("the loop did not record its end")
	}
	return s.Agents[0]
}

func TestALoopDoesItsRoundsWithFullAccess(t *testing.T) {
	w := fake(t, Loop{Rounds: 3, RoundLimit: time.Hour}, good)
	w.serve(t.Context())
	if len(w.calls) != 3 {
		t.Fatalf("%d rounds", len(w.calls))
	}
	last := w.calls[2].task
	if last.Access != adapter.Full || last.Timeout != time.Hour || last.Dir != "/w" || last.SessionID != "" {
		t.Errorf("%+v", last)
	}
	if !strings.HasPrefix(last.Prompt, "tidy up\n") || !strings.Contains(last.Prompt, "round 3.") || strings.Contains(last.Prompt, DoneWord) {
		t.Errorf("prompt %q", last.Prompt)
	}
	if s := w.agentNow(t); s.State != Ended || s.OK != 3 || s.Failed != 0 || s.Note != "did its 3 rounds" {
		t.Errorf("%+v", s)
	}
	rounds, err := RoundsOf(w.loop.ID)
	if err != nil || len(rounds) != 3 || rounds[2].N != 3 || rounds[2].Session != "antigravity/s3" || rounds[2].Answer != "ok" {
		t.Errorf("%+v %v", rounds, err)
	}
}

func TestNoRoundStartsAfterTheEndButARunningOneFinishes(t *testing.T) {
	w := fake(t, Loop{Until: start.Add(25 * time.Minute)}, good)
	w.serve(t.Context())
	if len(w.calls) != 3 || !w.clock.Equal(start.Add(30*time.Minute)) {
		t.Errorf("%d rounds until %s", len(w.calls), w.clock)
	}
}

func TestFailuresLengthenThePauseAndAGoodRoundResetsIt(t *testing.T) {
	w := fake(t, Loop{Rounds: 14}, func(n int, _ delegate.Task) (time.Duration, string, error) {
		if n == 11 {
			return time.Minute, "ok", nil
		}
		return 0, "", errors.New("no network")
	})
	w.serve(t.Context())
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second,
		320 * time.Second, 640 * time.Second, pauseMost, pauseMost, time.Minute, 5 * time.Second, 10 * time.Second}
	if !slices.Equal(w.gaps(), want) {
		t.Errorf("%v", w.gaps())
	}
	if s := w.agentNow(t); s.OK != 1 || s.Failed != 13 {
		t.Errorf("%+v", s)
	}
}

func TestQuickRoundsDoNotSpinAllNight(t *testing.T) {
	w := fake(t, Loop{Until: start.Add(8 * time.Hour)}, func(int, delegate.Task) (time.Duration, string, error) {
		return 5 * time.Second, "nothing to do", nil
	})
	w.serve(t.Context())
	if n := len(w.calls); n < 30 || n > 45 {
		t.Errorf("%d rounds in a night with nothing to do", n)
	}
}

func seedProfiles(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(variant.StorePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(variant.StorePath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(variant.StorePath()) })
}

func TestAPlanAtItsLimitWaitsForTheReset(t *testing.T) {
	reset := start.Add(3 * time.Hour)
	l := Loop{Rounds: 1, Agents: []Agent{{Name: "claude", CLI: "claude", Profile: "standard", Dir: "/w"}}}
	w := fake(t, l, good)
	w.usage = func(context.Context, *variant.Variant, bool) account.Usage {
		return account.Usage{Windows: []account.Window{{Name: "session", Pct: 95, ResetsAt: reset}, {Name: "week", Pct: 40, ResetsAt: reset.Add(99 * time.Hour)}}}
	}
	w.serve(t.Context())
	if len(w.calls) != 1 || !w.calls[0].at.Equal(reset.Add(time.Minute)) {
		t.Errorf("%+v", w.calls)
	}
}

func TestOnlyAnAgentWithoutANamedProfileFallsBack(t *testing.T) {
	seedProfiles(t, `
[[variant]]
cli = "claude"
name = "work"
home = "/h/work"
failover = ["spare"]
[[variant]]
cli = "claude"
name = "spare"
home = "/h/spare"
`)
	full := account.Usage{Windows: []account.Window{{Name: "week", Pct: 100, ResetsAt: start.Add(time.Hour)}}}
	for pinned, want := range map[bool]string{false: "spare", true: "work"} {
		l := Loop{Rounds: 1, Agents: []Agent{{Name: "claude@work", CLI: "claude", Profile: "work", Pinned: pinned, Dir: "/w"}}}
		w := fake(t, l, good)
		w.usage = func(_ context.Context, v *variant.Variant, _ bool) account.Usage {
			if v.Name == "work" {
				return full
			}
			return account.Usage{Windows: []account.Window{{Name: "week", Pct: 10}}}
		}
		w.serve(t.Context())
		if len(w.calls) != 1 || w.calls[0].task.Variant != want {
			t.Errorf("pinned=%v: %+v", pinned, w.calls)
		}
		_ = os.RemoveAll(dirOf(w.loop.ID))
	}
}

func TestStoppingAfterTheRoundLetsItFinish(t *testing.T) {
	var w *world
	w = fake(t, Loop{}, func(n int, _ delegate.Task) (time.Duration, string, error) {
		if n == 2 {
			close(w.finish)
		}
		return time.Hour, "ok", nil
	})
	w.serve(t.Context())
	if s := w.agentNow(t); len(w.calls) != 2 || s.OK != 2 || s.Note != "stopped after its round" {
		t.Errorf("%d rounds, %+v", len(w.calls), s)
	}
}

func TestStoppingAtOnceIsNoFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	w := fake(t, Loop{}, func(int, delegate.Task) (time.Duration, string, error) {
		cancel()
		return time.Minute, "", context.Canceled
	})
	w.serve(ctx)
	rounds, _ := RoundsOf(w.loop.ID)
	if s := w.agentNow(t); len(rounds) != 1 || rounds[0].Error != StoppedRound || s.Failed != 0 || s.Round != 1 {
		t.Errorf("%+v %+v", rounds, s)
	}
}

func TestOneConversationIsKeptUntilItKeepsFailing(t *testing.T) {
	w := fake(t, Loop{Rounds: 6, SameChat: true}, func(n int, _ delegate.Task) (time.Duration, string, error) {
		if n == 3 || n == 4 {
			return time.Minute, "", errors.New("prompt is too long")
		}
		return time.Minute, "ok", nil
	})
	w.serve(t.Context())
	var ids []string
	for _, c := range w.calls {
		ids = append(ids, c.task.SessionID)
	}
	if want := []string{"", "s1", "s2", "s3", "", "s5"}; !slices.Equal(ids, want) {
		t.Errorf("%q", ids)
	}
	if strings.Contains(w.calls[1].task.Prompt, "new conversation") {
		t.Errorf("%q", w.calls[1].task.Prompt)
	}
}

func TestAResumedLoopCountsOn(t *testing.T) {
	w := fake(t, Loop{Rounds: 2, SameChat: true}, good)
	w.serve(t.Context())
	old, _ := RoundsOf(w.loop.ID)
	again := newRunner(w.loop, old, w.finish)
	again.now, again.sleep, again.usage, again.run = w.now, w.sleep, w.usage, w.run
	again.serve(t.Context())
	if len(w.calls) != 4 || w.calls[2].task.SessionID != "s2" || !strings.Contains(w.calls[2].task.Prompt, "round 3.") {
		t.Errorf("%+v", w.calls)
	}
	if s := w.agentNow(t); s.OK != 4 || s.Round != 4 {
		t.Errorf("%+v", s)
	}
}

func TestAnAgentEndsWhenItSaysSo(t *testing.T) {
	w := fake(t, Loop{UntilDone: true}, func(n int, _ delegate.Task) (time.Duration, string, error) {
		if n == 1 {
			return time.Hour, "I will write " + DoneWord + " later", nil
		}
		return time.Hour, "All done.\n\n**" + DoneWord + "**\n", nil
	})
	w.serve(t.Context())
	if len(w.calls) != 2 || !strings.Contains(w.calls[0].task.Prompt, DoneWord) {
		t.Errorf("%+v", w.calls)
	}
}

func TestAPanicFailsTheRoundOnly(t *testing.T) {
	w := fake(t, Loop{Rounds: 1}, func(n int, _ delegate.Task) (time.Duration, string, error) {
		if n == 1 {
			panic("odd output")
		}
		return time.Hour, "ok", nil
	})
	w.serve(t.Context())
	if s := w.agentNow(t); len(w.calls) != 2 || s.OK != 1 {
		t.Errorf("%d calls, %+v", len(w.calls), s)
	}
}

func TestAgentsAreToldWhomTheyShareWith(t *testing.T) {
	two := []Agent{{Name: "a"}, {Name: "b"}}
	l := Loop{Prompt: "p", Agents: two}
	if p := prompt(l, 1, 1); !strings.Contains(p, "round 1 of agent 2 of 2") || !strings.Contains(p, "same folder") {
		t.Errorf("%q", p)
	}
	l.Race = "p"
	if p := prompt(l, 1, 1); strings.Contains(p, "same folder") {
		t.Errorf("%q", p)
	}
}

func TestParseUntil(t *testing.T) {
	for in, want := range map[string]time.Time{
		"07:00": start.Add(8 * time.Hour),
		"7:00":  start.Add(8 * time.Hour),
		"23:30": start.Add(30 * time.Minute),
		"23:00": start.Add(24 * time.Hour),
		"90m":   start.Add(90 * time.Minute),
	} {
		if got, err := ParseUntil(in, start); err != nil || !got.Equal(want) {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	for _, in := range []string{"", "morning", "25:00", "-1h", "0"} {
		if got, err := ParseUntil(in, start); err == nil {
			t.Errorf("%q: %s", in, got)
		}
	}
}

func TestTheLockSaysWhetherALoopRuns(t *testing.T) {
	const id = "lock-test"
	if err := os.MkdirAll(dirOf(id), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirOf(id)) })
	if err := saveLoop(Loop{ID: id, Race: "r"}); err != nil {
		t.Fatal(err)
	}
	if v, err := Load(id); err != nil || v.Running || !v.Interrupted() {
		t.Errorf("%+v %v", v, err)
	}
	if err := Stop(t.Context(), id, false); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Error(err)
	}
	release, err := filelock.Acquire(t.Context(), lockPath(id))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := Load(id); err != nil || !v.Running {
		t.Errorf("%+v %v", v, err)
	}
	if got, ok := OfRace("r"); !ok || got != id {
		t.Errorf("%q %v", got, ok)
	}
	// A process id nobody wrote yet must never be signalled.
	if err := Stop(t.Context(), id, false); err == nil || !strings.Contains(err.Error(), "still starting") {
		t.Error(err)
	}
	if _, err := Resume(t.Context(), id, time.Time{}); err == nil || !strings.Contains(err.Error(), "running already") {
		t.Error(err)
	}
	release()
	for _, bad := range []string{"", ".", "..", "../x", "a/b"} {
		if _, err := Load(bad); err == nil {
			t.Errorf("%q loaded", bad)
		}
	}
}

func TestACutLineIsSkipped(t *testing.T) {
	const id = "cut-test"
	if err := os.MkdirAll(dirOf(id), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirOf(id)) })
	if err := addRound(id, Round{N: 1}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(filepath.Join(dirOf(id), "rounds.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("\n{\"n\":2,\"ans")
	_ = f.Close()
	if err := addRound(id, Round{N: 3}); err != nil {
		t.Fatal(err)
	}
	if rs, err := RoundsOf(id); err != nil || len(rs) != 2 || rs[1].N != 3 {
		t.Errorf("%+v %v", rs, err)
	}
}

func TestAnAgentCannotStartALoop(t *testing.T) {
	t.Setenv(delegate.DepthEnv, "1")
	if _, err := Start(t.Context(), Options{Prompt: "x"}, func(string) {}); err == nil || !strings.Contains(err.Error(), "by a person") {
		t.Error(err)
	}
}

func TestAFolderThatHoldsTheHomeIsWarnedAbout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.UserHomeEnv, "")
	project := filepath.Join(home, "code")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{home: true, filepath.Dir(home): true, "/": true, project: false, home + "-other": false} {
		warned := strings.Contains(DirWarning(dir), "everything in "+dir)
		if warned != want {
			t.Errorf("%s: warned %v, want %v", dir, warned, want)
		}
	}
}

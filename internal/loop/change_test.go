// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/delegate"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/git"
	"github.com/maxpill/swrm/internal/race"
)

// held makes the loop count as running, as its process would.
func held(t *testing.T, id string) {
	t.Helper()
	release, err := filelock.Acquire(t.Context(), lockPath(id))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
}

func change(t *testing.T, id string, set func(*Loop)) {
	t.Helper()
	if _, err := Change(t.Context(), id, set, nil); err != nil {
		t.Error(err)
	}
}

func TestANewPromptCountsFromTheNextRound(t *testing.T) {
	var w *world
	w = fake(t, Loop{Rounds: 3}, func(n int, _ delegate.Task) (time.Duration, string, error) {
		if n == 2 {
			change(t, w.wants().ID, func(l *Loop) { l.Prompt = "write docs" })
		}
		return time.Hour, "ok", nil
	})
	w.serve(t.Context())
	var got []string
	for _, c := range w.calls {
		first, _, _ := strings.Cut(c.task.Prompt, "\n")
		got = append(got, first)
	}
	if want := []string{"tidy up", "tidy up", "write docs"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestTheEndMovesWhileTheLoopRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		to   time.Duration
		want int
	}{"later": {45 * time.Minute, 5}, "sooner": {5 * time.Minute, 1}, "never": {0, 9}} {
		t.Run(name, func(t *testing.T) {
			var w *world
			w = fake(t, Loop{Until: start.Add(25 * time.Minute)}, func(n int, _ delegate.Task) (time.Duration, string, error) {
				switch n {
				case 1:
					change(t, w.wants().ID, func(l *Loop) {
						if l.Until = start.Add(tc.to); tc.to == 0 {
							l.Until = time.Time{}
						}
					})
				case 9:
					close(w.finish)
				}
				return 10 * time.Minute, "ok", nil
			})
			w.serve(t.Context())
			if len(w.calls) != tc.want {
				t.Errorf("%d rounds, want %d", len(w.calls), tc.want)
			}
		})
	}
}

// A loop that is about to end holds the lock of whoever changes it.
func TestAChangeInTheLastMomentIsNotLost(t *testing.T) {
	w := fake(t, Loop{Rounds: 1}, good)
	id := w.wants().ID
	release, err := lockEdits(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() {
		w.serve(t.Context())
		close(served)
	}()
	for {
		v, err := Load(id)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Status.Agents) == 1 && v.Status.Agents[0].State == Ended {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	l := w.wants()
	l.Rounds = 3
	if err := saveLoop(l); err != nil {
		t.Fatal(err)
	}
	release()
	<-served
	if len(w.calls) != 3 {
		t.Errorf("%d rounds", len(w.calls))
	}
}

// two is a loop whose agents a and b each wait in every round for a word.
func two(t *testing.T) (w *world, say map[string]chan struct{}) {
	t.Helper()
	l := Loop{Agents: []Agent{
		{Name: "a", CLI: "antigravity", Profile: "standard", Dir: "/a"},
		{Name: "b", CLI: "antigravity", Profile: "standard", Dir: "/b"},
	}}
	w = fake(t, l, nil)
	say = map[string]chan struct{}{"/a": make(chan struct{}), "/b": make(chan struct{}), "/c": make(chan struct{})}
	w.run = func(ctx context.Context, task delegate.Task, _ func(string), on func(adapter.TaskEvent)) (delegate.Result, error) {
		on(adapter.TaskEvent{SessionID: "s", Text: "at work"})
		select {
		case <-ctx.Done():
			return delegate.Result{CLI: task.CLI, SessionID: "s"}, ctx.Err()
		case <-say[task.Dir]:
			w.pass(time.Hour)
			return delegate.Result{CLI: task.CLI, SessionID: "s", Text: "ok"}, nil
		}
	}
	return w, say
}

func until(t *testing.T, id, what string, ok func(View) bool) {
	t.Helper()
	for range 1000 {
		v, err := Load(id)
		if err != nil {
			t.Fatal(err)
		}
		if ok(v) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	v, _ := Load(id)
	t.Fatalf("never: %s: %+v", what, v)
}

func TestOneAgentStopsStartsAndIsJoinedWhileAnotherWorks(t *testing.T) {
	w, say := two(t)
	id := w.wants().ID
	held(t, id)
	served := make(chan struct{})
	go func() {
		w.serve(t.Context())
		close(served)
	}()
	is := func(i int, s State, round int) func(View) bool {
		return func(v View) bool {
			return len(v.Status.Agents) > i && v.Status.Agents[i].State == s && v.Status.Agents[i].Round == round
		}
	}
	until(t, id, "both work", func(v View) bool { return is(0, Working, 0)(v) && is(1, Working, 0)(v) })

	if err := StopAgent(t.Context(), id, "a", false); err != nil {
		t.Fatal(err)
	}
	until(t, id, "only a stopped", func(v View) bool { return is(0, Ended, 1)(v) && is(1, Working, 0)(v) })
	if err := StopAgent(t.Context(), id, "a", false); err == nil || !strings.Contains(err.Error(), "ended already") {
		t.Error(err)
	}
	if err := StartAgent(t.Context(), id, "b"); err == nil || !strings.Contains(err.Error(), "working already") {
		t.Error(err)
	}
	if err := StartAgent(t.Context(), id, "nobody"); err == nil || !strings.Contains(err.Error(), "it has a, b") {
		t.Error(err)
	}
	if err := StartAgent(t.Context(), id, "a"); err != nil {
		t.Fatal(err)
	}
	until(t, id, "a again", is(0, Working, 1))

	// A stop that waits for the round can be taken back.
	if err := StopAgent(t.Context(), id, "a", true); err != nil {
		t.Fatal(err)
	}
	if err := StartAgent(t.Context(), id, "a"); err != nil {
		t.Fatal(err)
	}
	say["/a"] <- struct{}{}
	until(t, id, "a goes on", is(0, Working, 2))

	if _, err := edit(t.Context(), id, func(v *View) error {
		v.Agents = append(v.Agents, Agent{Name: "c", CLI: "antigravity", Profile: "standard", Dir: "/c"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	until(t, id, "c works", is(2, Working, 0))

	for i, name := range []string{"a", "b", "c"} {
		if err := StopAgent(t.Context(), id, name, true); err != nil {
			t.Fatal(err)
		}
		say["/"+name] <- struct{}{}
		until(t, id, name+" ends", func(v View) bool { return v.Status.Agents[i].State == Ended })
	}
	<-served
	if lines, err := LiveOf(id, 2); err != nil || len(lines) != 1 || lines[0].Text != "at work" {
		t.Errorf("%+v %v", lines, err)
	}
	if v, err := Load(id); err != nil || v.Running || v.Status.Ended.IsZero() || v.Status.Agents[1].Session != "antigravity/s" {
		t.Errorf("%+v %v", v, err)
	}
}

func TestStartingAnAgentThatWaitsEndsTheWait(t *testing.T) {
	w := fake(t, Loop{Rounds: 2}, func(int, delegate.Task) (time.Duration, string, error) { return time.Second, "nothing", nil })
	held(t, w.wants().ID)
	w.sleep = func(context.Context, time.Duration, <-chan struct{}) { // the clock stands: only the start helps
		if err := StartAgent(t.Context(), w.wants().ID, "antigravity"); err != nil {
			t.Error(err)
		}
	}
	w.serve(t.Context())
	if len(w.calls) != 2 || w.calls[1].at.Sub(w.calls[0].at) != time.Second {
		t.Errorf("%+v", w.calls)
	}
}

func TestRemoveKeepsWorkNobodyTook(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "-q", "--allow-empty", "-m", "start"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = repo, git.Env()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	r, err := race.Start(t.Context(), repo, "clear out", "", "", []race.Agent{{Name: "codex", CLI: "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	more, err := race.Add(t.Context(), r.ID, []race.Agent{{Name: "codex", CLI: "codex"}})
	if err != nil || len(more) != 1 || more[0].Name != "codex-2" || more[0].Dir != filepath.Join(filepath.Dir(r.Agents[0].Worktree), "codex-2") {
		t.Fatalf("%+v %v", more, err)
	}
	id := r.ID
	if err := os.MkdirAll(dirOf(id), 0o700); err != nil {
		t.Fatal(err)
	}
	l := Loop{ID: id, Prompt: "p", Race: r.ID, Agents: []Agent{{Name: "codex", Dir: r.Agents[0].Dir}, {Name: "codex-2", Dir: more[0].Dir}}}
	if err := saveLoop(l); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(more[0].Dir, "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	var untaken *UntakenError
	if err := Remove(t.Context(), id, false); !errors.As(err, &untaken) || !slices.Equal(untaken.Agents, []string{"codex-2"}) {
		t.Fatalf("%v", err)
	}
	release, err := filelock.Acquire(t.Context(), lockPath(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := Remove(t.Context(), id, true); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatal(err)
	}
	release()
	if err := Remove(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{dirOf(id), r.Agents[0].Worktree, more[0].Worktree} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", gone, err)
		}
	}
	if _, err := Load(id); !errors.Is(err, errNoLoop) {
		t.Error(err)
	}
}

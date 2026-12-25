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
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/live"
	"github.com/maxpill/swrm/internal/race"
)

// editLimit is how long a change waits for another one.
const editLimit = 5 * time.Second

// lockEdits holds loop.json for one change, or for the end of the loop.
func lockEdits(ctx context.Context, id string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, editLimit)
	defer cancel()
	release, err := filelock.Acquire(ctx, filepath.Join(dirOf(id), "edit.lock"))
	if err != nil {
		return nil, fmt.Errorf("loop %s is being changed: %w", id, err)
	}
	return release, nil
}

// edit changes what is wanted of a loop. Its process, if it runs, takes that
// within changeEvery.
func edit(ctx context.Context, id string, change func(*View) error) (View, error) {
	if _, err := Load(id); err != nil { // the lock would make the folder
		return View{}, err
	}
	release, err := lockEdits(ctx, id)
	if err != nil {
		return View{}, err
	}
	defer release()
	v, err := Load(id)
	if err != nil {
		return View{}, err
	}
	if err := change(&v); err != nil {
		return View{}, err
	}
	return v, saveLoop(v.Loop)
}

// Change edits the settings of a loop and adds agents to it. A running round
// ends on the old prompt. The View says whether a process is there to take it.
func Change(ctx context.Context, id string, set func(*Loop), add []Want) (View, error) {
	if err := fromAShell(); err != nil {
		return View{}, err
	}
	return edit(ctx, id, func(v *View) error {
		set(&v.Loop)
		if strings.TrimSpace(v.Prompt) == "" {
			return errors.New("a loop needs a prompt")
		}
		if !slices.ContainsFunc(add, func(w Want) bool { return w.Count > 0 }) {
			return nil
		}
		agents, err := resolve(ctx, add, v.Dir)
		if err != nil {
			return err
		}
		if n := len(v.Agents) + len(agents); n > MaxAgents {
			return fmt.Errorf("%d agents are too many; a loop takes up to %d", n, MaxAgents)
		}
		names := make([]string, 0, len(v.Agents)+len(agents))
		for _, a := range slices.Concat(v.Agents, agents) {
			names = append(names, a.CLI+profileMark(a.Profile))
		}
		for i, name := range race.Unique(names)[len(v.Agents):] {
			agents[i].Name, agents[i].Dir = name, v.Dir
		}
		if v.Race != "" {
			racers, err := race.Add(ctx, v.Race, racersOf(agents))
			if err != nil {
				return err
			}
			for i, a := range racers {
				agents[i].Name, agents[i].Dir = a.Name, a.Dir
			}
		}
		v.Agents = append(slices.Clone(v.Agents), agents...)
		return nil
	})
}

func profileMark(profile string) string {
	if profile == "standard" {
		return ""
	}
	return "@" + profile
}

func racersOf(agents []Agent) []race.Agent {
	out := make([]race.Agent, len(agents))
	for i, a := range agents {
		out[i] = race.Agent{Name: a.Name, CLI: a.CLI, Profile: a.Profile}
	}
	return out
}

// agentAt is the place of a named agent.
func (v View) agentAt(name string) (int, error) {
	i := slices.IndexFunc(v.Agents, func(a Agent) bool { return a.Name == name })
	if i < 0 || i >= len(v.Status.Agents) {
		names := make([]string, len(v.Agents))
		for i, a := range v.Agents {
			names[i] = a.Name
		}
		return 0, fmt.Errorf("loop %s has no agent %q; it has %s", v.ID, name, strings.Join(names, ", "))
	}
	return i, nil
}

// StopAgent ends one agent and leaves the others: at once, or after its round.
// The loop ends with its last agent.
func StopAgent(ctx context.Context, id, name string, afterRound bool) error {
	at := 0
	_, err := edit(ctx, id, func(v *View) (err error) {
		if !v.Running {
			return fmt.Errorf("loop %s is not running", id)
		}
		if at, err = v.agentAt(name); err != nil {
			return err
		}
		if v.Status.Agents[at].State == Ended {
			return fmt.Errorf("%s has ended already", name)
		}
		if v.Agents[at].Stop = StopNow; afterRound {
			v.Agents[at].Stop = StopAfterRound
		}
		return nil
	})
	if err != nil || afterRound {
		return err
	}
	return await(ctx, stopLimit, func() (bool, error) {
		v, err := Load(id)
		return err == nil && (!v.Running || v.Status.Agents[at].State == Ended), err
	}, name+" has not ended yet")
}

// StartAgent starts an agent of a running loop again, ends its wait, or takes
// back a stop that has not come yet.
func StartAgent(ctx context.Context, id, name string) error {
	if err := fromAShell(); err != nil {
		return err
	}
	_, err := edit(ctx, id, func(v *View) error {
		if !v.Running {
			return fmt.Errorf("loop %s is not running", id)
		}
		i, err := v.agentAt(name)
		if err != nil {
			return err
		}
		a := &v.Agents[i]
		if v.Status.Agents[i].State == Working && a.Stop == "" {
			return fmt.Errorf("%s is working already", name)
		}
		if v.Status.Agents[i].State != Working {
			a.Starts++
		}
		a.Stop = ""
		return nil
	})
	return err
}

// UntakenError says whose work a removal would lose.
type UntakenError struct {
	ID     string
	Agents []string
}

func (e *UntakenError) Error() string {
	return fmt.Sprintf("%s changed files you have not taken: swrm race diff %s <agent>, or --force to drop them", strings.Join(e.Agents, ", "), e.ID)
}

// Untaken names the agents of a loop whose work nobody has merged.
func Untaken(ctx context.Context, id string) ([]string, error) {
	v, err := Load(id)
	if err != nil || v.Race == "" {
		return nil, err
	}
	r, err := race.Load(v.Race)
	if err != nil || !r.Cleaned.IsZero() {
		return nil, err
	}
	return race.Unmerged(ctx, r)
}

// Remove deletes a loop that has ended, with its worktrees and branches. Its
// conversations stay. Without force it keeps work nobody has taken.
func Remove(ctx context.Context, id string, force bool) error {
	untaken, err := Untaken(ctx, id)
	if err != nil {
		return err
	}
	if len(untaken) > 0 && !force {
		return &UntakenError{ID: id, Agents: untaken}
	}
	v, err := Load(id)
	if err != nil {
		return err
	}
	release, err := lockEdits(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	if held, err := filelock.Held(lockPath(id)); err != nil || held {
		return errors.Join(err, fmt.Errorf("loop %s is running; stop it first", id))
	}
	if v.Race != "" {
		r, err := race.Load(v.Race)
		if err != nil {
			return err
		}
		if r.Cleaned.IsZero() {
			if err := nobodyIn(ctx, r, force); err != nil {
				return err
			}
			if err := race.Clean(ctx, r); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(dirOf(id))
}

// nobodyIn refuses to take a folder away from under an open session. blind goes
// on when the CLIs do not say which are open.
func nobodyIn(ctx context.Context, r race.Race, blind bool) error {
	open, err := live.Read(ctx, adapter.All())
	if err != nil && !blind {
		return err
	}
	for _, a := range r.Agents {
		if slices.ContainsFunc(open, func(l adapter.LiveSession) bool { return a.Has(l.Cwd) }) {
			return fmt.Errorf("a session is open in the folder of %s; close it first", a.Name)
		}
	}
	return nil
}

// await asks done again and again, for at most limit.
func await(ctx context.Context, limit time.Duration, done func() (bool, error), late string) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		if ok, err := done(); ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", late, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

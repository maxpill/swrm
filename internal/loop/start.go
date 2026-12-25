// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/delegate"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/git"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/variant"
)

const (
	// DefaultRoundLimit is when a round that hangs is ended.
	DefaultRoundLimit = time.Hour
	// MaxAgents stops a typing slip from starting a hundred.
	MaxAgents = 20
	// startLimit is how long the loop's process has to report for duty, and
	// stopLimit how long its agents have to end.
	startLimit = 15 * time.Second
	stopLimit  = 15 * time.Second
)

// Place is where the agents work.
type Place int

const (
	// Auto is Worktrees for two agents or more in a git repository, else Here.
	Auto Place = iota
	// Here is the folder the loop was started in, shared by every agent.
	Here
	// Worktrees gives each agent a git worktree and a branch, as a race does.
	Worktrees
)

// Want is how many agents of one CLI to start. A blank Profile resolves like a
// direct launch in the folder. Loose lets a named one that a direct launch would
// pick anyway fall back like a blank one.
type Want struct {
	CLI, Profile string
	Count        int
	Loose        bool
}

// Options are a loop to start.
type Options struct {
	Prompt     string
	Dir        string
	Agents     []Want
	Place      Place
	Until      time.Time
	Rounds     int
	RoundLimit time.Duration
	SameChat   bool
	UntilDone  bool
	Awake      bool
}

// ParseUntil reads when a loop stops: the next 07:00, or 8h from now.
func ParseUntil(s string, now time.Time) (time.Time, error) {
	if at, err := time.Parse("15:04", s); err == nil {
		return nextClock(at.Hour(), at.Minute(), now), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(d).Round(0), nil
	}
	return time.Time{}, fmt.Errorf("an end is a time such as 07:00 or a duration such as 8h, not %q", s)
}

func nextClock(hour, minute int, now time.Time) time.Time {
	y, m, d := now.Date()
	at := time.Date(y, m, d, hour, minute, 0, 0, now.Location())
	if !at.After(now) {
		at = time.Date(y, m, d+1, hour, minute, 0, 0, now.Location())
	}
	return at
}

// CanSplit reports whether agents in dir can get a worktree each: it is in a git
// repository with a commit.
func CanSplit(ctx context.Context, dir string) bool {
	_, err := git.Line(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	return err == nil
}

// Start records a loop and starts the process that runs it. note gets what the
// user should know and nothing stops for.
func Start(ctx context.Context, o Options, note func(string)) (Loop, error) {
	if err := fromAShell(); err != nil {
		return Loop{}, err
	}
	if strings.TrimSpace(o.Prompt) == "" {
		return Loop{}, errors.New("a loop needs a prompt")
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return Loop{}, err
	}
	agents, err := resolve(ctx, o.Agents, dir)
	if err != nil {
		return Loop{}, err
	}
	l := Loop{
		Prompt: o.Prompt, Dir: dir, Until: o.Until, Rounds: o.Rounds, RoundLimit: cmp.Or(o.RoundLimit, DefaultRoundLimit),
		SameChat: o.SameChat, UntilDone: o.UntilDone, Awake: o.Awake, Started: time.Now(),
	}
	if o.Place == Auto {
		if o.Place = Here; len(agents) > 1 && CanSplit(ctx, dir) {
			o.Place = Worktrees
		}
	}
	if o.Place == Here {
		if err := free(dir); err != nil {
			return Loop{}, err
		}
		for i := range agents {
			agents[i].Dir = dir
		}
	} else {
		if left, err := git.Line(ctx, dir, "status", "--porcelain"); err == nil && left != "" {
			note("uncommitted changes here stay out of the loop; the agents start from the last commit")
		}
		r, err := race.Start(ctx, dir, o.Prompt, "", "", racersOf(agents))
		if err != nil {
			return Loop{}, err
		}
		l.Race = r.ID
		for i, a := range r.Agents {
			agents[i].Name, agents[i].Dir = a.Name, a.Dir
		}
	}
	l.Agents = agents
	if l.ID, err = reserve(cmp.Or(l.Race, race.Slug(o.Prompt), "loop")); err != nil {
		return Loop{}, err
	}
	if err := saveLoop(l); err != nil {
		return Loop{}, err
	}
	return l, spawn(ctx, l)
}

// Resume runs a loop that ended or was cut off again. A zero until keeps its
// end; one that has passed moves to the next time the clock shows it. Agents the
// user stopped stay so, except those named here, or all when no other is left.
func Resume(ctx context.Context, id string, until time.Time, names ...string) (Loop, error) {
	if err := fromAShell(); err != nil {
		return Loop{}, err
	}
	v, err := edit(ctx, id, func(v *View) error {
		if v.Running {
			return fmt.Errorf("loop %s is running already", id)
		}
		for _, name := range names {
			i, err := v.agentAt(name)
			if err != nil {
				return err
			}
			v.Agents[i].Stop = ""
		}
		if !slices.ContainsFunc(v.Agents, func(a Agent) bool { return a.Stop == "" }) {
			for i := range v.Agents {
				v.Agents[i].Stop = ""
			}
		}
		for _, a := range v.Agents {
			if st, err := os.Stat(a.Dir); err != nil || !st.IsDir() {
				return fmt.Errorf("%s has no folder to work in any more: %s", a.Name, a.Dir)
			}
		}
		if v.Race == "" {
			if err := free(v.Dir); err != nil {
				return err
			}
		}
		now := time.Now()
		switch {
		case !until.IsZero():
			v.Until = until
		case !v.Until.IsZero() && !v.Until.After(now):
			at := v.Until.Local()
			v.Until = nextClock(at.Hour(), at.Minute(), now)
		}
		return nil
	})
	if err != nil {
		return Loop{}, err
	}
	// The old process id may belong to someone else by now.
	v.Status.PID = 0
	if err := saveStatus(id, v.Status); err != nil {
		return Loop{}, err
	}
	return v.Loop, spawn(ctx, v.Loop)
}

// Stop ends a loop: at once, its running rounds included, or after them.
func Stop(ctx context.Context, id string, afterRound bool) error {
	v, err := Load(id)
	if err != nil {
		return err
	}
	if !v.Running {
		return fmt.Errorf("loop %s is not running", id)
	}
	if v.Status.PID == 0 {
		return fmt.Errorf("loop %s is still starting; try again", id)
	}
	if afterRound {
		return syscall.Kill(v.Status.PID, syscall.SIGUSR1)
	}
	if err := syscall.Kill(v.Status.PID, syscall.SIGTERM); err != nil {
		return err
	}
	return await(ctx, stopLimit, func() (bool, error) {
		held, err := filelock.Held(lockPath(id))
		return !held, err
	}, "loop "+id+" has not ended yet")
}

// fromAShell keeps an agent that swrm runs from starting agents of its own
// that nothing holds back.
func fromAShell() error {
	depth, err := delegate.Depth()
	if err == nil && depth > 0 {
		err = errors.New("a loop is started by a person, not by an agent that swrm runs")
	}
	return err
}

func free(dir string) error {
	release, err := delegate.LockDir(dir)
	if err != nil {
		return err
	}
	release()
	return nil
}

// resolve turns the wanted counts into named agents, and refuses one that
// could not run a single round.
func resolve(ctx context.Context, wants []Want, dir string) ([]Agent, error) {
	vs, err := variant.Load()
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	installed := adapter.DetectAll(dctx, adapter.All())
	cancel()
	var agents []Agent
	var names []string
	for _, w := range wants {
		if w.Count == 0 {
			continue
		}
		a, ok := adapter.ByID(w.CLI)
		if !ok {
			return nil, fmt.Errorf("no adapter for %q", w.CLI)
		}
		if !installed[w.CLI].Installed {
			return nil, fmt.Errorf("%s is not installed (swrm install %s)", a.Info().DisplayName, w.CLI)
		}
		if err := delegate.CanTake(a, adapter.Full); err != nil {
			return nil, err
		}
		profile := func(name string) (string, error) {
			v, _, err := launch.Prepare(vs, w.CLI, name, dir, nil, func(v *variant.Variant, _ bool) *variant.Variant { return v })
			if err != nil {
				return "", err
			}
			return v.Name, nil
		}
		named, err := profile(w.Profile)
		if err != nil {
			return nil, err
		}
		pinned := w.Profile != ""
		if pinned && w.Loose {
			direct, err := profile("")
			pinned = err != nil || direct != named
		}
		name := w.CLI + profileMark(named)
		for range w.Count {
			names = append(names, name)
			agents = append(agents, Agent{CLI: w.CLI, Profile: named, Pinned: pinned})
		}
	}
	if len(agents) == 0 {
		return nil, errors.New("a loop needs at least one agent")
	}
	if len(agents) > MaxAgents {
		return nil, fmt.Errorf("%d agents are too many; a loop takes up to %d", len(agents), MaxAgents)
	}
	for i, name := range race.Unique(names) {
		agents[i].Name = name
	}
	return agents, nil
}

// reserve makes the state folder of a new loop and returns its id.
func reserve(name string) (string, error) {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		id := name
		if n > 1 {
			id += "-" + strconv.Itoa(n)
		}
		if err := os.Mkdir(dirOf(id), 0o700); err == nil {
			return id, nil
		} else if !os.IsExist(err) {
			return "", err
		}
	}
}

// spawn starts the loop's process in a session of its own, so closing the
// terminal does not end it, and waits until it has taken over.
func spawn(ctx context.Context, l Loop) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(LogPath(l.ID), os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	cmd := exec.Command(exe, "loop", "run", l.ID)
	cmd.Dir, cmd.Stdout, cmd.Stderr = l.Dir, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	ctx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	for {
		if v, err := Load(l.ID); err == nil && v.Status.PID == cmd.Process.Pid {
			return nil
		}
		select {
		case <-exited:
			if v, err := Load(l.ID); err == nil && v.Status.PID == cmd.Process.Pid {
				return nil
			}
			return fmt.Errorf("loop %s did not start: %s", l.ID, lastLine(LogPath(l.ID)))
		case <-ctx.Done():
			return fmt.Errorf("loop %s has not reported yet: %w; see %s", l.ID, ctx.Err(), LogPath(l.ID))
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func lastLine(path string) string {
	data, _ := os.ReadFile(path)
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	return string(lines[len(lines)-1])
}

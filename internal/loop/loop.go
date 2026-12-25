// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package loop repeats one prompt in several agents, unattended, until it is
// told to stop. A process of its own runs the rounds, so a loop outlives the
// terminal and the swrm that started it.
package loop

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/race"
)

// Loop is one prompt and the agents that repeat it.
type Loop struct {
	ID     string  `json:"id"`
	Prompt string  `json:"prompt"`
	Dir    string  `json:"dir"` // where it was started
	Agents []Agent `json:"agents"`
	// Race is the race whose worktrees the agents work in, "" when they work in Dir.
	Race string `json:"race,omitempty"`
	// Until is when no further round starts; zero is never.
	Until time.Time `json:"until,omitzero"`
	// Rounds is how many rounds each agent does in one run; 0 is no limit.
	Rounds     int           `json:"rounds,omitempty"`
	RoundLimit time.Duration `json:"roundLimit"`
	// SameChat continues one conversation instead of opening one per round.
	SameChat bool `json:"sameChat,omitempty"`
	// UntilDone lets an agent end its own rounds by answering DoneWord.
	UntilDone bool      `json:"untilDone,omitempty"`
	Awake     bool      `json:"awake,omitempty"`
	Started   time.Time `json:"started"`
}

// Agent is one CLI in the loop. Pinned is a profile the user named: only the
// others fall back to another account.
type Agent struct {
	Name    string `json:"name"`
	CLI     string `json:"cli"`
	Profile string `json:"profile"`
	Pinned  bool   `json:"pinned,omitempty"`
	Dir     string `json:"dir"`
	// Stop is when the user wants this agent to end, "" for no wish of its own.
	Stop Halt `json:"stop,omitempty"`
	// Starts counts how often the user started it again: a number the loop has
	// not acted on yet is a start.
	Starts int `json:"starts,omitempty"`
}

// Halt is how an agent is told to end.
type Halt string

const (
	StopNow        Halt = "now"
	StopAfterRound Halt = "after its round"
)

// State is what an agent of a loop is doing.
type State string

const (
	Working State = "working"
	Waiting State = "waiting"
	Ended   State = "ended"
)

// Status is the loop now, written by the process that runs it.
type Status struct {
	PID    int           `json:"pid"`
	Agents []AgentStatus `json:"agents"`
	// Finishing marks a loop that ends once its running rounds do.
	Finishing bool      `json:"finishing,omitempty"`
	Ended     time.Time `json:"ended,omitzero"`
	// Problem is what the loop could not do for itself, such as keep the Mac awake.
	Problem string `json:"problem,omitempty"`
}

// AgentStatus is one agent now. Note is the tool it runs, what it waits for or
// why it ended.
type AgentStatus struct {
	State   State     `json:"state"`
	Round   int       `json:"round"`
	OK      int       `json:"ok"`
	Failed  int       `json:"failed"`
	Profile string    `json:"profile"`
	Since   time.Time `json:"since"`
	Until   time.Time `json:"until,omitzero"`
	Note    string    `json:"note,omitempty"`
	// Session is the conversation of the running round, or of the last one.
	Session string `json:"session,omitempty"`
	// Changes is what its worktree holds since the start, nil where agents share
	// a folder.
	Changes *race.Changes `json:"changes,omitempty"`
}

// Round is one finished turn. Session is its key in the session list, "" when
// it failed before its conversation began.
type Round struct {
	Agent   string        `json:"agent"`
	N       int           `json:"n"`
	Profile string        `json:"profile"`
	Session string        `json:"session,omitempty"`
	Started time.Time     `json:"started"`
	Took    time.Duration `json:"took"`
	Error   string        `json:"error,omitempty"`
	Answer  string        `json:"answer,omitempty"`
}

// View is a loop as a reader sees it.
type View struct {
	Loop
	Status  Status `json:"status"`
	Running bool   `json:"running"`
}

// Interrupted marks a loop whose process died without ending it.
func (v View) Interrupted() bool { return !v.Running && v.Status.Ended.IsZero() }

// Counts sums the rounds of every agent.
func (v View) Counts() (ok, failed int) {
	for _, a := range v.Status.Agents {
		ok, failed = ok+a.OK, failed+a.Failed
	}
	return ok, failed
}

func stateDir() string { return filepath.Join(config.Home(), "state", "loop") }

func dirOf(id string) string { return filepath.Join(stateDir(), id) }

func lockPath(id string) string { return filepath.Join(dirOf(id), "lock") }

// LogPath is where the loop's process writes what it has to say.
func LogPath(id string) string { return filepath.Join(dirOf(id), "log") }

// List is every loop on record: the running ones first, then the newest.
func List() ([]View, error) {
	entries, err := os.ReadDir(stateDir())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var out []View
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		v, err := Load(e.Name())
		if errors.Is(err, errNoLoop) { // being made or removed right now
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b View) int {
		if a.Running != b.Running {
			if a.Running {
				return -1
			}
			return 1
		}
		return cmp.Or(b.Started.Compare(a.Started), strings.Compare(a.ID, b.ID))
	})
	return out, errors.Join(errs...)
}

var errNoLoop = errors.New("no loop")

// Load reads one loop.
func Load(id string) (View, error) {
	if id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return View{}, fmt.Errorf("%w %q", errNoLoop, id)
	}
	var v View
	err := readJSON(loopPath(id), &v.Loop)
	if os.IsNotExist(err) {
		return View{}, fmt.Errorf("%w %q — `swrm loop list` shows them", errNoLoop, id)
	}
	if err != nil {
		return View{}, err
	}
	// Asked before the status is read: a loop that ends in between is then
	// shown as running once more, never as interrupted.
	if v.Running, err = filelock.Held(lockPath(id)); err != nil {
		return View{}, err
	}
	if err := readJSON(filepath.Join(dirOf(id), "status.json"), &v.Status); err != nil && !os.IsNotExist(err) {
		return View{}, err
	}
	// Its process outlives the last round by a moment.
	v.Running = v.Running && v.Status.Ended.IsZero()
	return v, nil
}

// OfRace is the running loop that works in the worktrees of a race.
func OfRace(id string) (string, bool) {
	vs, _ := List()
	for _, v := range vs {
		if v.Running && v.Race == id {
			return v.ID, true
		}
	}
	return "", false
}

// RoundsOf is every finished round, the oldest first.
func RoundsOf(id string) ([]Round, error) {
	data, err := os.ReadFile(filepath.Join(dirOf(id), "rounds.jsonl"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Round
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r Round
		// A line cut short by a crash is a round nobody can read, not an error.
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out, sc.Err()
}

func addRound(id string, r Round) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dirOf(id), "rounds.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// The newline comes first, so a line a crash cut short spoils only itself.
	_, err = f.Write(append([]byte{'\n'}, line...))
	return errors.Join(err, f.Close())
}

func readJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

func loopPath(id string) string { return filepath.Join(dirOf(id), "loop.json") }

func saveLoop(l Loop) error { return writeJSON(loopPath(l.ID), l) }

func saveStatus(id string, s Status) error {
	return writeJSON(filepath.Join(dirOf(id), "status.json"), s)
}

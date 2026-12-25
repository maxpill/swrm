// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package race gives several agents the same task, each in a git worktree of
// its own, and brings the chosen result back.
package race

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/git"
	"github.com/maxpill/swrm/internal/search"
)

// Race is one task and the agents on it.
type Race struct {
	ID      string    `json:"id"`
	Task    string    `json:"task"`
	Repo    string    `json:"repo"` // its main checkout
	Base    string    `json:"base"` // the commit every agent starts from
	Test    string    `json:"test,omitempty"`
	Started time.Time `json:"started"`
	Agents  []Agent   `json:"agents"`
	Picked  *Pick     `json:"picked,omitempty"`
	// Cleaned marks a race whose worktrees are gone. The record stays: it is what
	// ties its sessions to the repository.
	Cleaned time.Time `json:"cleaned,omitzero"`
}

// Agent is one CLI on the task. Dir is where it starts, Worktree or a folder in it.
type Agent struct {
	Name     string   `json:"name"`
	CLI      string   `json:"cli"`
	Profile  string   `json:"profile"`
	Worktree string   `json:"worktree"`
	Dir      string   `json:"dir"`
	Branch   string   `json:"branch"`
	Tested   *TestRun `json:"tested,omitempty"`
}

// TestRun is the last run of the race's test command, on the files of Tree.
type TestRun struct {
	OK   bool          `json:"ok"`
	At   time.Time     `json:"at"`
	Took time.Duration `json:"took"`
	Tree string        `json:"tree"`
}

// Pick is the agent whose work was merged, and the files it was.
type Pick struct {
	Agent string `json:"agent"`
	Tree  string `json:"tree"`
}

// Dir holds the worktrees of every race.
func Dir() string { return filepath.Join(config.Home(), "race") }

func stateDir() string { return filepath.Join(config.Home(), "state", "race") }

func statePath(id string) string { return filepath.Join(stateDir(), id+".json") }

// IDIn is the race a session in cwd belongs to, for dir as Dir returned it.
// It reads nothing.
func IDIn(dir, cwd string) string {
	if len(cwd) <= len(dir) || config.PathKey(cwd[:len(dir)]) != config.PathKey(dir) || cwd[len(dir)] != '/' {
		return ""
	}
	id, _, below := strings.Cut(cwd[len(dir)+1:], "/")
	if !below {
		return ""
	}
	return id
}

// Has reports whether cwd is in the agent's worktree.
func (a Agent) Has(cwd string) bool {
	return cwd != "" && strings.HasPrefix(config.PathKey(filepath.Clean(cwd))+"/", config.PathKey(a.Worktree)+"/")
}

// Agent finds an agent by name.
func (r Race) Agent(name string) (Agent, error) {
	names := make([]string, len(r.Agents))
	for i, a := range r.Agents {
		if a.Name == name {
			return a, nil
		}
		names[i] = a.Name
	}
	return Agent{}, fmt.Errorf("race %s has no agent %q — it has %s", r.ID, name, strings.Join(names, ", "))
}

// List is every race on record, the newest first.
func List() ([]Race, error) {
	entries, err := os.ReadDir(stateDir())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var out []Race
	var errs []error
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || strings.HasPrefix(id, ".") {
			continue
		}
		r, err := Load(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Race) int { return cmp.Or(b.Started.Compare(a.Started), strings.Compare(a.ID, b.ID)) })
	return out, errors.Join(errs...)
}

// Load reads one race.
func Load(id string) (Race, error) {
	if id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return Race{}, fmt.Errorf("no race %q", id)
	}
	data, err := os.ReadFile(statePath(id))
	if os.IsNotExist(err) {
		return Race{}, fmt.Errorf("no race %q — `swrm race list` shows them", id)
	}
	if err != nil {
		return Race{}, err
	}
	var r Race
	if err := json.Unmarshal(data, &r); err != nil {
		return Race{}, fmt.Errorf("%s: %w", statePath(id), err)
	}
	return r, nil
}

func save(r Race) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(statePath(r.ID), append(data, '\n'), 0o600)
}

func lock(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return nil, err
	}
	return filelock.Acquire(ctx, filepath.Join(stateDir(), ".lock"))
}

// update changes the record on disk under the lock.
func update(ctx context.Context, id string, change func(*Race)) error {
	release, err := lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	r, err := Load(id)
	if err != nil {
		return err
	}
	change(&r)
	return save(r)
}

// Worktrees is where the races of repo ran, removed worktrees included.
func Worktrees(repo string) ([]string, error) {
	rs, err := List()
	var out []string
	for _, r := range rs {
		if config.PathKey(r.Repo) != config.PathKey(repo) {
			continue
		}
		for _, a := range r.Agents {
			out = append(out, a.Worktree)
		}
	}
	return out, err
}

// Start makes a worktree and a branch for each agent, all from one commit.
// Agents come with CLI, Profile and Name; dir is where the user stands in the
// repository. A start that fails takes back what it made.
func Start(ctx context.Context, dir, task, test, base string, agents []Agent) (Race, error) {
	roots, err := git.Worktrees(ctx, dir)
	if err != nil {
		return Race{}, err
	}
	commit, err := git.Line(ctx, dir, "rev-parse", "--verify", "--end-of-options", cmp.Or(base, "HEAD")+"^{commit}")
	if err != nil {
		return Race{}, fmt.Errorf("no commit to start from: %w", err)
	}
	prefix, err := git.Line(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return Race{}, err
	}
	release, err := lock(ctx)
	if err != nil {
		return Race{}, err
	}
	defer release()
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return Race{}, err
	}
	// The CLIs record the folder they run in with its links resolved.
	home, err := filepath.EvalSymlinks(Dir())
	if err != nil {
		return Race{}, err
	}
	id, err := freeID(ctx, roots[0], task)
	if err != nil {
		return Race{}, err
	}
	r := Race{ID: id, Task: task, Repo: roots[0], Base: commit, Test: test, Started: time.Now()}
	names := make([]string, len(agents))
	for i, a := range agents {
		names[i] = a.Name
	}
	for i, name := range Unique(names) {
		a := agents[i]
		a.Name = name
		a.Worktree, a.Branch = filepath.Join(home, id, a.Name), "race/"+id+"/"+a.Name
		r.Agents = append(r.Agents, a)
	}
	// On record first, so a start that is killed can still be cleaned.
	if err := save(r); err != nil {
		return Race{}, err
	}
	if err := makeWorktrees(ctx, dir, prefix, r, r.Agents); err != nil {
		undo := context.WithoutCancel(ctx)
		if cerr := remove(undo, r); cerr != nil {
			return Race{}, errors.Join(err, cerr)
		}
		return Race{}, errors.Join(err, os.Remove(statePath(id)))
	}
	return r, save(r)
}

// makeWorktrees gives each agent a branch and a folder at the race's base, and
// its Dir: the folder the user stood in, or the top one when that is not there.
func makeWorktrees(ctx context.Context, dir, prefix string, r Race, agents []Agent) error {
	for i, a := range agents {
		if _, err := git.Run(ctx, dir, "worktree", "add", "--quiet", "-b", a.Branch, a.Worktree, r.Base); err != nil {
			return err
		}
		at := filepath.Join(a.Worktree, prefix)
		if fi, err := os.Stat(at); err != nil || !fi.IsDir() {
			at = a.Worktree
		}
		agents[i].Dir = at
	}
	return nil
}

// Add brings more agents into a race, from the commit the others began at.
func Add(ctx context.Context, id string, agents []Agent) ([]Agent, error) {
	release, err := lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	r, err := Load(id)
	if err != nil {
		return nil, err
	}
	if !r.Cleaned.IsZero() {
		return nil, fmt.Errorf("race %s was cleaned; its worktrees are gone", id)
	}
	old := r
	names := make([]string, 0, len(r.Agents)+len(agents))
	for _, a := range slices.Concat(r.Agents, agents) {
		names = append(names, a.Name)
	}
	first := r.Agents[0]
	home := filepath.Dir(first.Worktree)
	added := slices.Clone(agents)
	for i, name := range Unique(names)[len(r.Agents):] {
		a := &added[i]
		a.Name, a.Worktree, a.Branch = name, filepath.Join(home, name), "race/"+id+"/"+name
	}
	r.Agents = slices.Concat(r.Agents, added)
	if err := save(r); err != nil {
		return nil, err
	}
	prefix, err := filepath.Rel(first.Worktree, first.Dir)
	if err == nil {
		added = r.Agents[len(old.Agents):]
		err = makeWorktrees(ctx, r.Repo, prefix, r, added)
	}
	if err != nil {
		undo := remove(context.WithoutCancel(ctx), Race{Repo: r.Repo, Agents: added})
		if undo != nil { // on record, so that a clean still finds it
			return nil, errors.Join(err, undo)
		}
		return nil, errors.Join(err, save(old))
	}
	return added, save(r)
}

// Unique numbers the names that repeat: claude, claude-2, claude-3.
func Unique(names []string) []string {
	out := make([]string, 0, len(names))
	for _, base := range names {
		name := base
		for n := 2; slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, name) }); n++ {
			name = base + "-" + strconv.Itoa(n)
		}
		out = append(out, name)
	}
	return out
}

// Slug is the first words of a task as a name, "" when it has none.
func Slug(task string) string {
	words := strings.FieldsFunc(search.Fold(task), func(c rune) bool { return (c < 'a' || c > 'z') && (c < '0' || c > '9') })
	name := ""
	for _, w := range words[:min(3, len(words))] {
		if len(name)+len(w) > 24 {
			break
		}
		name = strings.TrimPrefix(name+"-"+w, "-")
	}
	return name
}

// freeID names a race after the first words of its task.
func freeID(ctx context.Context, repo, task string) (string, error) {
	name := cmp.Or(Slug(task), "race")
	for n := 1; ; n++ {
		id := name
		if n > 1 {
			id += "-" + strconv.Itoa(n)
		}
		taken, err := git.Line(ctx, repo, "for-each-ref", "--count=1", "refs/heads/race/"+id)
		if err != nil {
			return "", err
		}
		_, noState := os.Lstat(statePath(id))
		_, noDir := os.Lstat(filepath.Join(Dir(), id))
		if taken == "" && os.IsNotExist(noState) && os.IsNotExist(noDir) {
			return id, nil
		}
	}
}

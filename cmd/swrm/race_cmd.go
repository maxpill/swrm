// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/git"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/live"
	"github.com/maxpill/swrm/internal/loop"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/stats"
	"github.com/maxpill/swrm/internal/tablaunch"
	"github.com/maxpill/swrm/internal/terminaltab"
	"github.com/maxpill/swrm/internal/variant"
)

const raceUsage = `swrm race "<task>" <cli>[@profile] <cli>[@profile]… [--test CMD] [--base REF]`

// openRaceTab is the outside world; tests replace it.
var openRaceTab = tablaunch.Open

type raceOptions struct {
	Task, Test, Base string
	Agents           []string
}

func parseRaceArgs(args []string) (raceOptions, error) {
	var o raceOptions
	var rest []string
	for i := 0; i < len(args); i++ {
		name, val, given := strings.Cut(args[i], "=")
		switch {
		case name == "--test" || name == "--base":
			if !given {
				if i++; i < len(args) {
					val = args[i]
				}
			}
			if strings.TrimSpace(val) == "" {
				return o, fmt.Errorf("%s needs a value — usage: %s", name, raceUsage)
			}
			if name == "--test" {
				o.Test = val
			} else {
				o.Base = val
			}
		case strings.HasPrefix(args[i], "-") && !strings.Contains(args[i], " "):
			return o, fmt.Errorf("unknown flag %q — usage: %s", args[i], raceUsage)
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) < 3 || strings.TrimSpace(rest[0]) == "" {
		return o, fmt.Errorf("a race needs a task and at least two agents — usage: %s", raceUsage)
	}
	o.Task, o.Agents = rest[0], rest[1:]
	return o, nil
}

// runRace handles `swrm race`.
func runRace(args []string) error {
	ctx, cancel := interruptible()
	defer cancel()
	if len(args) == 0 {
		return raceList(nil)
	}
	switch args[0] {
	case "list":
		return raceList(args[1:])
	case "show":
		return raceShow(ctx, args[1:])
	case "diff":
		return raceDiff(ctx, args[1:])
	case "pick":
		return racePick(ctx, args[1:])
	case "clean":
		return raceClean(ctx, args[1:])
	}
	o, err := parseRaceArgs(args)
	if err != nil {
		return err
	}
	return raceStart(ctx, o)
}

// raceFlags splits args into positional ones and the given flags.
func raceFlags(verb string, args []string, usage string, want int, flags ...string) ([]string, map[string]bool, error) {
	set := map[string]bool{}
	var pos []string
	for _, a := range args {
		switch {
		case slices.Contains(flags, a):
			set[a] = true
		case strings.HasPrefix(a, "-"):
			return nil, nil, fmt.Errorf("unknown flag %q — usage: swrm race %s %s", a, verb, usage)
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) != want {
		return nil, nil, fmt.Errorf("usage: swrm race %s %s", verb, usage)
	}
	return pos, set, nil
}

func raceStart(ctx context.Context, o raceOptions) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := git.Root(ctx, cwd)
	if err != nil {
		return err
	}
	vs, err := variant.Load()
	if err != nil {
		return err
	}
	dctx, stop := context.WithTimeout(ctx, 10*time.Second)
	installed := adapter.DetectAll(dctx, adapter.All())
	stop()
	syncBeforeLaunch()
	agents := make([]race.Agent, len(o.Agents))
	prompts := make([][]string, len(o.Agents))
	envs := make([][]string, len(o.Agents))
	for i, arg := range o.Agents {
		t, err := handoffTarget(arg)
		if err != nil {
			return err
		}
		a, _ := adapter.ByID(t.CLI)
		if !installed[t.CLI].Installed {
			return fmt.Errorf("%s is not installed (swrm install %s)", a.Info().DisplayName, t.CLI)
		}
		if prompts[i], err = a.InitialPromptArgs(o.Task); err != nil {
			return fmt.Errorf("%s cannot start with a task: %w", t.CLI, err)
		}
		// The worktree is a new folder; a profile bound to this one still counts.
		v, env, err := launch.Prepare(vs, t.CLI, t.Variant, cwd, nil, func(v *variant.Variant, explicit bool) *variant.Variant {
			picked, note := account.Failover(ctx, vs, v, explicit)
			if note != "" {
				fmt.Fprintln(os.Stderr, "swrm:", note)
			}
			return picked
		})
		if err != nil {
			return fmt.Errorf("%s: %w", arg, err)
		}
		if r := guard.CheckAll(ctx, t.CLI, env); r.Level == guard.Block {
			return fmt.Errorf("%s: %s", arg, r.Message)
		}
		profile := "standard"
		if v != nil {
			profile = v.Name
		}
		name := t.CLI
		if profile != "standard" {
			name += "@" + profile
		}
		agents[i], envs[i] = race.Agent{Name: name, CLI: t.CLI, Profile: profile}, env
	}
	if left, err := git.Line(ctx, root, "status", "--porcelain"); err == nil && left != "" {
		fmt.Fprintln(os.Stderr, "swrm: uncommitted changes here stay out of the race; it starts from a commit")
	}
	r, err := race.Start(ctx, cwd, o.Task, o.Test, o.Base, agents)
	if err != nil {
		return err
	}
	fmt.Printf("race %s · %d agents from %s\n", r.ID, len(r.Agents), r.Base[:8])
	tabs := terminaltab.SupportedHere()
	if !tabs {
		fmt.Println("this terminal takes no new tabs from swrm; start each agent yourself:")
	}
	for i, a := range r.Agents {
		ad, _ := adapter.ByID(a.CLI)
		spec, err := ad.LaunchCommand(a.Dir, prompts[i])
		if err != nil {
			return err
		}
		if spec.Dir == "" {
			spec.Dir = a.Dir
		}
		byHand := terminaltab.Command(a.CLI+"@"+a.Profile, process.Spec{Dir: a.Dir, Args: append([]string{"--"}, prompts[i]...)})
		if !tabs {
			fmt.Println("  " + byHand)
			continue
		}
		warning, err := openRaceTab(a.CLI, a.Profile, spec, envs[i])
		var blocked tablaunch.BlockedError
		switch {
		case errors.As(err, &blocked):
			fmt.Printf("%s not started: %s\n", a.Name, err)
		case err != nil:
			fmt.Printf("%s: no tab was opened; start it yourself:\n  %s\n", a.Name, byHand)
		default:
			fmt.Printf("%s started in a new tab\n", a.Name)
		}
		if warning != "" {
			fmt.Fprintln(os.Stderr, warning)
		}
	}
	fmt.Printf("\nswrm race show %s · diff %s <agent> · pick %s <agent> · clean %s\n", r.ID, r.ID, r.ID, r.ID)
	return nil
}

func raceList(args []string) error {
	if _, _, err := raceFlags("list", args, "", 0); err != nil {
		return err
	}
	rs, err := race.List()
	if err != nil {
		fmt.Fprintln(os.Stderr, "swrm:", err)
	}
	rs = slices.DeleteFunc(rs, func(r race.Race) bool { return !r.Cleaned.IsZero() })
	if len(rs) == 0 {
		fmt.Printf("no races — start one: %s\n", raceUsage)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, r := range rs {
		var names []string
		for _, a := range r.Agents {
			if r.Picked != nil && r.Picked.Agent == a.Name {
				a.Name += " (picked)"
			}
			names = append(names, a.Name)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.ID, r.Started.Local().Format("2006-01-02 15:04"),
			strings.Join(names, ", "), adapter.Truncate(oneLine(adapter.StripControls(r.Task)), 60))
	}
	return w.Flush()
}

// openRace loads a race whose worktrees still exist.
func openRace(id string) (race.Race, error) {
	r, err := race.Load(id)
	if err == nil && !r.Cleaned.IsZero() {
		err = fmt.Errorf("race %s was cleaned; its conversations are in `swrm sessions`", id)
	}
	return r, err
}

// raceRow is one agent as `race show` reports it.
type raceRow struct {
	race.Agent
	State    string        `json:"state"`
	Sessions []string      `json:"sessions,omitempty"`
	Took     time.Duration `json:"took,omitempty"`
	Cost     float64       `json:"cost,omitempty"`
	race.Changes
	Stale  bool   `json:"testStale,omitempty"`
	Picked bool   `json:"picked,omitempty"`
	Error  string `json:"error,omitempty"`
}

func raceShow(ctx context.Context, args []string) error {
	test := ""
	args = slices.Clone(args)
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, "--test="); ok {
			if test = strings.TrimSpace(v); test == "" {
				return errors.New("--test= needs a command")
			}
			args[i] = "--test"
		}
	}
	pos, set, err := raceFlags("show", args, "<id> [--test[=CMD]] [--json]", 1, "--test", "--json")
	if err != nil {
		return err
	}
	r, err := openRace(pos[0])
	if err != nil {
		return err
	}
	if test != "" {
		if err := race.SetTest(ctx, r.ID, test); err != nil {
			return err
		}
		r.Test = test
	}
	if set["--test"] {
		for _, a := range r.Agents {
			run, out, err := race.RunTest(ctx, r, a)
			if err != nil {
				return fmt.Errorf("%s: %w", a.Name, err)
			}
			if !run.OK && !set["--json"] {
				fmt.Printf("── %s: %s failed\n%s\n\n", a.Name, adapter.StripControls(r.Test), lastLines(adapter.StripControls(out), 15))
			}
		}
		if r, err = race.Load(r.ID); err != nil {
			return err
		}
	}
	rows := raceRows(ctx, r)
	if set["--json"] {
		return json.NewEncoder(os.Stdout).Encode(struct {
			race.Race
			Agents []raceRow `json:"agents"`
		}{r, rows})
	}
	fmt.Printf("%s · %s · from %s in %s\n%s\n\n", r.ID, r.Started.Local().Format("2006-01-02 15:04"), r.Base[:8],
		adapter.StripControls(r.Repo), adapter.Truncate(oneLine(adapter.StripControls(r.Task)), 200))
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		_, _ = fmt.Fprintln(w, raceLine(r, row))
	}
	return w.Flush()
}

func raceLine(r race.Race, row raceRow) string {
	name := row.Name
	if row.Picked {
		name += " (picked)"
	}
	took, cost, changes := "-", "-", "no changes"
	if row.Took > 0 {
		took = row.Took.Round(time.Second).String()
	}
	if row.Cost > 0 {
		cost = fmt.Sprintf("$%.2f", row.Cost)
	}
	if row.Files > 0 {
		files := "files"
		if row.Files == 1 {
			files = "file"
		}
		changes = fmt.Sprintf("%d %s +%d −%d", row.Files, files, row.Added, row.Removed)
	}
	if row.Error != "" {
		changes = adapter.StripControls(oneLine(row.Error))
	}
	tests := ""
	switch {
	case row.Tested == nil && r.Test != "":
		tests = "not tested"
	case row.Tested == nil:
	case row.Tested.OK:
		tests = "tests pass"
	default:
		tests = "tests fail"
	}
	if row.Stale {
		tests += " (before its last change)"
	}
	return strings.Join([]string{name, row.State, took, cost, changes, tests}, "\t")
}

// raceRows gathers what each agent has done. A part that cannot be read leaves
// its column blank and says so on stderr.
func raceRows(ctx context.Context, r race.Race) []raceRow {
	cache, _ := session.Load(config.SessionCachePath())
	warnScan(session.MergeScan(cache, cache.Scan(ctx, adapter.All())))
	running, liveErr := live.Read(ctx, adapter.All())
	costs, costErr := stats.CostBySession(ctx)
	for _, err := range []error{liveErr, costErr} {
		if err != nil {
			fmt.Fprintln(os.Stderr, "swrm:", err)
		}
	}
	rows := make([]raceRow, len(r.Agents))
	for i, a := range r.Agents {
		row := raceRow{Agent: a, State: "not started", Picked: r.Picked != nil && r.Picked.Agent == a.Name}
		var last time.Time
		for _, s := range cache.Sessions {
			if s.CLI != a.CLI || !a.Has(s.Cwd) {
				continue
			}
			row.State = "closed"
			if !tellsLive(a.CLI) {
				row.State = "started"
			}
			row.Sessions = append(row.Sessions, session.Key(s))
			row.Cost += costs[session.Key(s)]
			if s.LastActiveAt.After(last) {
				last = s.LastActiveAt
			}
		}
		for _, l := range running {
			if l.CLI == a.CLI && a.Has(l.Cwd) {
				row.State = live.Says(l)
				if l.State == adapter.LiveWorking {
					last = time.Now()
				}
				break
			}
		}
		if last.After(r.Started) {
			row.Took = last.Sub(r.Started)
		}
		var err error
		if row.Changes, err = race.ChangesOf(ctx, r, a); err != nil {
			row.Error = err.Error()
		}
		row.Stale = a.Tested != nil && row.Error == "" && a.Tested.Tree != row.Tree
		rows[i] = row
	}
	return rows
}

// tellsLive reports whether a CLI says which of its sessions are running.
func tellsLive(cli string) bool {
	a, _ := adapter.ByID(cli)
	_, ok := a.(adapter.LiveProber)
	return ok
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func raceDiff(ctx context.Context, args []string) error {
	pos, _, err := raceFlags("diff", args, "<id> <agent>", 2)
	if err != nil {
		return err
	}
	r, err := openRace(pos[0])
	if err != nil {
		return err
	}
	a, err := r.Agent(pos[1])
	if err != nil {
		return err
	}
	tree, err := git.Snapshot(ctx, a.Worktree)
	if err != nil {
		return err
	}
	// Git's own pager and colours; ctrl+c belongs to them.
	cmd := exec.Command("git", "diff", r.Base, tree)
	cmd.Dir, cmd.Env = a.Worktree, git.Env()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// raceOpen names the agents that still have a session open.
func raceOpen(ctx context.Context, r race.Race, only string) ([]string, error) {
	running, err := live.Read(ctx, adapter.All())
	var out []string
	for _, a := range r.Agents {
		if only != "" && a.Name != only {
			continue
		}
		for _, l := range running {
			if a.Has(l.Cwd) && (only == "" || l.State == adapter.LiveWorking || l.State == adapter.LiveWaiting) {
				out = append(out, a.Name)
				break
			}
		}
	}
	return out, err
}

func racePick(ctx context.Context, args []string) error {
	pos, set, err := raceFlags("pick", args, "<id> <agent> [--force]", 2, "--force")
	if err != nil {
		return err
	}
	r, err := openRace(pos[0])
	if err != nil {
		return err
	}
	a, err := r.Agent(pos[1])
	if err != nil {
		return err
	}
	if id, ok := loop.OfRace(r.ID); ok && !set["--force"] {
		return fmt.Errorf("loop %s still works there — `swrm loop stop %s`, or --force picks what it has so far", id, id)
	}
	if !set["--force"] {
		busy, err := raceOpen(ctx, r, a.Name)
		if err != nil {
			return fmt.Errorf("cannot tell whether %s is done: %w — --force picks it anyway", a.Name, err)
		}
		if len(busy) > 0 {
			return fmt.Errorf("%s is not done yet — --force picks what it has so far", a.Name)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := race.Merge(ctx, r, a, cwd); err != nil {
		return err
	}
	fmt.Printf("%s's changes are staged here — review and commit them, then `swrm race clean %s --force` drops the rest\n", a.Name, r.ID)
	return nil
}

func raceClean(ctx context.Context, args []string) error {
	pos, set, err := raceFlags("clean", args, "<id> [--force] [--yes]", 1, "--force", "--yes")
	if err != nil {
		return err
	}
	r, err := openRace(pos[0])
	if err != nil {
		return err
	}
	if id, ok := loop.OfRace(r.ID); ok {
		return fmt.Errorf("loop %s still works there — `swrm loop stop %s` first", id, id)
	}
	open, err := raceOpen(ctx, r, "")
	if err != nil && !set["--force"] {
		return fmt.Errorf("cannot tell whether the agents are closed: %w — --force cleans anyway", err)
	}
	lost, err := race.Unmerged(ctx, r)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		fmt.Printf("still open: %s\n", strings.Join(open, ", "))
	}
	if len(lost) > 0 {
		fmt.Printf("work not merged anywhere: %s\n", strings.Join(lost, ", "))
	}
	if (len(open) > 0 || len(lost) > 0) && !set["--force"] {
		return fmt.Errorf("nothing was removed — --force removes the worktrees anyway")
	}
	for _, a := range r.Agents {
		if !tellsLive(a.CLI) {
			fmt.Printf("%s does not say whether it is still running\n", a.Name)
		}
	}
	if !set["--yes"] && !confirm(fmt.Sprintf("remove %d worktrees and their branches? [y/N] ", len(r.Agents))) {
		fmt.Println("cancelled")
		return nil
	}
	if err := race.Clean(ctx, r); err != nil {
		return err
	}
	fmt.Printf("race %s cleaned; its conversations stay\n", r.ID)
	return nil
}

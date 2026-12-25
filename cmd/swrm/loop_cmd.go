// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/loop"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/stats"
)

const loopUsage = `swrm loop "<prompt>" <cli>[@profile][=N]… [--until 07:00] [--rounds N] [--round-limit 1h] [--here|--worktrees] [--same-chat] [--until-done] [--no-awake]`

func parseLoopArgs(args []string, now time.Time) (o loop.Options, targets []string, err error) {
	o = loop.Options{Awake: loop.CanKeepAwake()}
	args = splitFlags(args, "--until", "--rounds", "--round-limit")
	var rest []string
	for i := 0; i < len(args); i++ {
		a, val := args[i], ""
		switch a {
		case "--until", "--rounds", "--round-limit":
			if i++; i >= len(args) || args[i] == "" {
				return o, nil, fmt.Errorf("%s needs a value — usage: %s", a, loopUsage)
			}
			val = args[i]
		}
		switch a {
		case "--until":
			if o.Until, err = loop.ParseUntil(val, now); err != nil {
				return o, nil, err
			}
		case "--rounds":
			if o.Rounds, err = strconv.Atoi(val); err != nil || o.Rounds < 1 {
				return o, nil, fmt.Errorf("--rounds takes a number from 1, not %q", val)
			}
		case "--round-limit":
			if o.RoundLimit, err = time.ParseDuration(val); err != nil || o.RoundLimit <= 0 {
				return o, nil, fmt.Errorf("--round-limit takes a duration such as 30m or 2h, not %q", val)
			}
		case "--here", "--worktrees":
			if o.Place != loop.Auto {
				return o, nil, errors.New("--here and --worktrees exclude each other")
			}
			if o.Place = loop.Here; a == "--worktrees" {
				o.Place = loop.Worktrees
			}
		case "--same-chat":
			o.SameChat = true
		case "--until-done":
			o.UntilDone = true
		case "--no-awake":
			o.Awake = false
		default:
			if len(a) > 1 && a[0] == '-' && !strings.Contains(a, " ") {
				return o, nil, fmt.Errorf("unknown flag %q — usage: %s", a, loopUsage)
			}
			rest = append(rest, a)
		}
	}
	if len(rest) < 2 || strings.TrimSpace(rest[0]) == "" {
		return o, nil, fmt.Errorf("a loop needs a prompt and at least one agent — usage: %s", loopUsage)
	}
	o.Prompt = rest[0]
	return o, rest[1:], nil
}

// parseLoopTarget reads claude@work=3.
func parseLoopTarget(arg string) (loop.Want, error) {
	name, n, counted := strings.Cut(arg, "=")
	w := loop.Want{Count: 1}
	if counted {
		var err error
		if w.Count, err = strconv.Atoi(n); err != nil || w.Count < 1 {
			return w, fmt.Errorf("%q: the number of agents is a number from 1", arg)
		}
	}
	t, err := handoffTarget(name)
	w.CLI, w.Profile = t.CLI, t.Variant
	return w, err
}

// runLoop handles `swrm loop`.
func runLoop(args []string) error {
	if len(args) == 0 {
		return loopList(nil)
	}
	switch args[0] {
	case "run": // the loop's own process, see loop.spawn
		return loopRun(args[1:])
	case "list":
		return loopList(args[1:])
	}
	ctx, cancel := interruptible()
	defer cancel()
	switch args[0] {
	case "show":
		return loopShow(ctx, args[1:])
	case "stop":
		return loopStop(ctx, args[1:])
	case "resume":
		return loopResume(ctx, args[1:])
	case "change":
		return loopChange(ctx, args[1:])
	case "rm":
		return loopRemove(ctx, args[1:])
	}
	o, targets, err := parseLoopArgs(args, time.Now())
	if err != nil {
		return err
	}
	return loopStart(ctx, o, targets)
}

func loopStart(ctx context.Context, o loop.Options, targets []string) error {
	var err error
	if o.Prompt == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		o.Prompt = string(data)
	}
	var clis []string
	for _, arg := range targets {
		w, err := parseLoopTarget(arg)
		if err != nil {
			return err
		}
		o.Agents, clis = append(o.Agents, w), append(clis, w.CLI)
	}
	if o.Dir, err = os.Getwd(); err != nil {
		return err
	}
	if w := loop.DirWarning(o.Dir); w != "" {
		askNote("swrm: " + w)
	}
	for _, w := range loop.Preflight(ctx, clis) {
		askNote("swrm: " + w.Text)
	}
	syncBeforeLaunch()
	l, err := loop.Start(ctx, o, func(s string) { askNote("swrm: " + s) })
	if err != nil {
		return err
	}
	loopStarted(l)
	return nil
}

func loopStarted(l loop.Loop) {
	names := make([]string, len(l.Agents))
	for i, a := range l.Agents {
		names[i] = a.Name
	}
	fmt.Printf("loop %s runs in the background · %s · %s\n", l.ID, strings.Join(names, ", "), loopEnd(l))
	if l.Awake {
		fmt.Println("the Mac stays awake while it runs, as long as the lid is open")
	}
	fmt.Printf("\nswrm loop show %s · stop %s\n", l.ID, l.ID)
}

func loopEnd(l loop.Loop) string {
	var ends []string
	if !l.Until.IsZero() {
		ends = append(ends, "until "+l.Until.Local().Format("Mon 15:04"))
	}
	if l.Rounds > 0 {
		ends = append(ends, loop.RoundCount(l.Rounds)+" each")
	}
	if len(ends) == 0 {
		return "until you stop it"
	}
	return strings.Join(ends, " or ")
}

// loopRun is the background process: SIGTERM ends the rounds, SIGUSR1 lets
// them finish.
func loopRun(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: swrm loop run <id>")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	finish := make(chan struct{})
	go func() {
		<-usr1
		close(finish)
	}()
	return loop.Run(ctx, args[0], finish)
}

func loopList(args []string) error {
	if err := noArgs("loop list", args); err != nil {
		return err
	}
	vs, err := loop.List()
	if err != nil {
		fmt.Fprintln(os.Stderr, "swrm:", err)
	}
	if len(vs) == 0 {
		fmt.Printf("no loops — start one: %s\n", loopUsage)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, v := range vs {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", v.ID, loop.Says(v), v.Started.Local().Format("2006-01-02 15:04"),
			loop.Tally(v), adapter.Truncate(oneLine(adapter.StripControls(v.Prompt)), 60))
	}
	return w.Flush()
}

// loopRow is one agent as `loop show` reports it.
type loopRow struct {
	loop.Agent
	Now     loop.AgentStatus `json:"now"`
	Cost    float64          `json:"cost,omitempty"`
	Changes *race.Changes    `json:"changes,omitempty"`
	Rounds  []loop.Round     `json:"rounds,omitempty"`
}

func loopShow(ctx context.Context, args []string) error {
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: swrm loop show <id> [--json]")
	}
	v, err := loop.Load(args[0])
	if err != nil {
		return err
	}
	rows, err := loopRows(ctx, v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "swrm:", err)
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(struct {
			loop.View
			Agents []loopRow `json:"agents"`
		}{v, rows})
	}
	fmt.Printf("%s · %s · since %s · %s\n%s\n%s\n\n", v.ID, loop.Says(v), v.Started.Local().Format("2006-01-02 15:04"), loopEnd(v.Loop),
		adapter.StripControls(v.Dir), adapter.Truncate(oneLine(adapter.StripControls(v.Prompt)), 200))
	if v.Status.Problem != "" {
		fmt.Printf("%s\n\n", adapter.StripControls(v.Status.Problem))
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		_, _ = fmt.Fprintln(w, loopLine(v, row, time.Now()))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, row := range rows {
		if len(row.Rounds) == 0 {
			continue
		}
		last := row.Rounds[len(row.Rounds)-1]
		says := last.Answer
		if last.Error != "" {
			says = last.Error
		}
		head := fmt.Sprintf("── %s · round %d · %s", row.Name, last.N, last.Started.Add(last.Took).Local().Format("15:04"))
		if last.Session != "" {
			head += " · " + last.Session
		}
		fmt.Printf("\n%s\n%s\n", head, adapter.StripControls(lastLines(says, 12)))
	}
	if v.Interrupted() {
		fmt.Printf("\nthe loop was cut off; `swrm loop resume %s` goes on\n", v.ID)
	}
	if v.Race != "" {
		fmt.Printf("\nswrm race diff %s <agent> · pick %s <agent> · clean %s\n", v.Race, v.Race, v.Race)
	}
	return nil
}

func loopLine(v loop.View, row loopRow, now time.Time) string {
	var took time.Duration
	for _, r := range row.Rounds {
		took += r.Took
	}
	cost, changes := "-", ""
	if row.Cost > 0 {
		cost = fmt.Sprintf("$%.2f", row.Cost)
	}
	if c := row.Changes; c != nil {
		if changes = "no changes"; c.Files > 0 {
			changes = fmt.Sprintf("%d files +%d −%d", c.Files, c.Added, c.Removed)
		}
	}
	return strings.Join([]string{row.Name, fmt.Sprintf("%d ok, %d failed", row.Now.OK, row.Now.Failed), took.Round(time.Second).String(), cost, changes,
		adapter.Truncate(adapter.StripControls(loop.Doing(v, row.Now, now)), 100)}, "\t")
}

// loopRows joins each agent with its rounds, cost and changes. What cannot be
// read is left out and reported beside the rest.
func loopRows(ctx context.Context, v loop.View) ([]loopRow, error) {
	rounds, err := loop.RoundsOf(v.ID)
	errs := []error{err}
	costs, err := stats.CostBySession(ctx)
	errs = append(errs, err)
	rows := make([]loopRow, len(v.Agents))
	for i, a := range v.Agents {
		rows[i].Agent = a
		if i < len(v.Status.Agents) {
			rows[i].Now = v.Status.Agents[i]
		}
		seen := map[string]bool{}
		for _, r := range rounds {
			if r.Agent != a.Name {
				continue
			}
			rows[i].Rounds = append(rows[i].Rounds, r)
			if !seen[r.Session] {
				seen[r.Session] = true
				rows[i].Cost += costs[r.Session]
			}
		}
	}
	if v.Race == "" {
		return rows, errors.Join(errs...)
	}
	r, err := race.Load(v.Race)
	if err != nil || !r.Cleaned.IsZero() {
		return rows, errors.Join(append(errs, err)...)
	}
	for i := range rows {
		a, err := r.Agent(rows[i].Name)
		if err == nil {
			var c race.Changes
			if c, err = race.ChangesOf(ctx, r, a); err == nil {
				rows[i].Changes = &c
			}
		}
		errs = append(errs, err)
	}
	return rows, errors.Join(errs...)
}

func loopStop(ctx context.Context, args []string) error {
	after := slices.Contains(args, "--after-round")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--after-round" })
	id, agent, err := loopAgent(args)
	switch {
	case err != nil:
		return fmt.Errorf("%w — usage: swrm loop stop <id> [agent] [--after-round]", err)
	case agent != "":
		err = loop.StopAgent(ctx, id, agent, after)
	default:
		err = loop.Stop(ctx, id, after)
	}
	if err != nil {
		return err
	}
	what, ends := "loop "+id, "its running rounds are"
	if agent != "" {
		what, ends = agent, "its running round is"
	}
	if after {
		fmt.Printf("%s ends once %s done\n", what, ends)
	} else {
		fmt.Printf("%s stopped\n", what)
	}
	return nil
}

// loopAgent reads a loop's id and, after it, the name of one agent.
func loopAgent(args []string) (id, agent string, err error) {
	if i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }); i >= 0 {
		return "", "", fmt.Errorf("unknown flag %q", args[i])
	}
	switch len(args) {
	case 1:
		return args[0], "", nil
	case 2:
		return args[0], args[1], nil
	}
	return "", "", errors.New("name a loop, and an agent if you mean only one")
}

func loopResume(ctx context.Context, args []string) error {
	args = splitFlags(args, "--until")
	var until time.Time
	var err error
	if i := slices.Index(args, "--until"); i >= 0 {
		if i+1 >= len(args) {
			return errors.New("--until needs a time such as 07:00")
		}
		if until, err = loop.ParseUntil(args[i+1], time.Now()); err != nil {
			return err
		}
		args = slices.Delete(slices.Clone(args), i, i+2)
	}
	id, agent, err := loopAgent(args)
	if err != nil {
		return fmt.Errorf("%w — usage: swrm loop resume <id> [agent] [--until 07:00]", err)
	}
	var names []string
	if agent != "" {
		names = []string{agent}
		if v, err := loop.Load(id); err == nil && v.Running {
			if !until.IsZero() {
				return fmt.Errorf("loop %s is running; `swrm loop change %s --until` moves its end", id, id)
			}
			if err := loop.StartAgent(ctx, id, agent); err != nil {
				return err
			}
			fmt.Printf("%s goes on\n", agent)
			return nil
		}
	}
	syncBeforeLaunch()
	l, err := loop.Resume(ctx, id, until, names...)
	if err != nil {
		return err
	}
	loopStarted(l)
	return nil
}

const loopChangeUsage = `swrm loop change <id> [--prompt "<prompt>"|-] [--until 07:00|8h|never] [--rounds N] [--add <cli>[@profile][=N]]…`

// loopEdit is what `loop change` was asked for.
type loopEdit struct {
	id  string
	set []func(*loop.Loop)
	add []loop.Want
}

func parseLoopChange(args []string, now time.Time) (e loopEdit, err error) {
	args = splitFlags(args, "--prompt", "--until", "--rounds", "--add")
	for i := 0; i < len(args); i++ {
		flag := args[i]
		if !strings.HasPrefix(flag, "-") {
			if e.id != "" {
				return e, fmt.Errorf("unexpected %q — usage: %s", flag, loopChangeUsage)
			}
			e.id = flag
			continue
		}
		if i++; i >= len(args) || args[i] == "" {
			return e, fmt.Errorf("%s needs a value — usage: %s", flag, loopChangeUsage)
		}
		val := args[i]
		switch flag {
		case "--prompt":
			if val == "-" {
				data, err := io.ReadAll(os.Stdin)
				if err != nil {
					return e, err
				}
				val = string(data)
			}
			e.set = append(e.set, func(l *loop.Loop) { l.Prompt = val })
		case "--until":
			var at time.Time
			if val != "never" {
				if at, err = loop.ParseUntil(val, now); err != nil {
					return e, err
				}
			}
			e.set = append(e.set, func(l *loop.Loop) { l.Until = at })
		case "--rounds":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return e, fmt.Errorf("--rounds takes a number, 0 for no limit, not %q", val)
			}
			e.set = append(e.set, func(l *loop.Loop) { l.Rounds = n })
		case "--add":
			w, err := parseLoopTarget(val)
			if err != nil {
				return e, err
			}
			e.add = append(e.add, w)
		default:
			return e, fmt.Errorf("unknown flag %q — usage: %s", flag, loopChangeUsage)
		}
	}
	if e.id == "" || len(e.set)+len(e.add) == 0 {
		return e, fmt.Errorf("name a loop and what to change — usage: %s", loopChangeUsage)
	}
	return e, nil
}

func loopChange(ctx context.Context, args []string) error {
	e, err := parseLoopChange(args, time.Now())
	if err != nil {
		return err
	}
	if len(e.add) > 0 {
		syncBeforeLaunch()
	}
	v, err := loop.Change(ctx, e.id, func(l *loop.Loop) {
		for _, set := range e.set {
			set(l)
		}
	}, e.add)
	if err != nil {
		return err
	}
	names := make([]string, len(v.Agents))
	for i, a := range v.Agents {
		names[i] = a.Name
	}
	fmt.Printf("loop %s changed · %s · %s\n", v.ID, strings.Join(names, ", "), loopEnd(v.Loop))
	if v.Running {
		fmt.Println("running rounds finish on the old prompt")
	} else {
		fmt.Printf("it is not running; `swrm loop resume %s` goes on with it\n", v.ID)
	}
	return nil
}

func loopRemove(ctx context.Context, args []string) error {
	force := slices.Contains(args, "--force")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--force" })
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: swrm loop rm <id> [--force]")
	}
	if err := loop.Remove(ctx, args[0], force); err != nil {
		return err
	}
	fmt.Printf("loop %s removed; its conversations stay\n", args[0])
	return nil
}

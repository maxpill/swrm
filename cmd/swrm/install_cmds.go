// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/doctor"
	"github.com/maxpill/swrm/internal/install"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

// runInstall handles `swrm install <cli>…` and `swrm update <cli>…|--all`. One
// that fails does not keep the others from running.
func runInstall(update bool, args []string) error {
	verb := "install"
	if update {
		verb = "update"
	}
	all, yes, sync := false, false, syncAuto
	var ids []string
	for _, a := range args {
		switch {
		case a == "--all" && update:
			all = true
		case a == "--yes" || a == "-y":
			yes = true
		case !update && sync.read(a):
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q for swrm %s", a, verb)
		default:
			ids = append(ids, a)
		}
	}
	if all && len(ids) > 0 {
		return fmt.Errorf("--all updates every installed CLI — leave out %s", strings.Join(ids, ", "))
	}
	ctx := context.Background()
	if len(ids) == 0 {
		dets := adapter.DetectAll(ctx, adapter.All())
		if !all {
			fmt.Println("available:")
		}
		for _, a := range adapter.All() {
			id, state := a.Info().ID, "not installed"
			if det := dets[id]; det.Installed {
				state = det.Version
				ids = append(ids, id)
			}
			if !all {
				fmt.Printf("  %-14s %s\n", id, state)
			}
		}
		if !all {
			return nil
		}
	}
	var jobs []installJob
	failed := 0
	fail := func(id string, err error) {
		fmt.Fprintf(os.Stderr, "swrm: %s: %v\n", id, err)
		failed++
	}
	for _, id := range ids {
		j, err := newInstallJob(update, id)
		if err != nil {
			if len(ids) == 1 {
				return err
			}
			fail(id, err)
			continue
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return fmt.Errorf("nothing to %s", verb)
	}
	fmt.Printf("%s via the vendors' official channels:\n\n", verb)
	for _, j := range jobs {
		fmt.Printf("  %-14s %s\n                 docs: %s\n", j.id, j.cmd, j.docs)
	}
	fmt.Println()
	if !yes && !confirm("run it? [y/N] ") {
		return fmt.Errorf("aborted")
	}
	var done []string
	for _, j := range jobs {
		before, _ := j.adapter.Detect(ctx)
		if len(jobs) > 1 {
			fmt.Printf("\n── %s\n", j.id)
		}
		c := install.ShellCmd(ctx, j.cmd)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			fail(j.id, err)
			continue
		}
		after, _ := j.adapter.Detect(ctx)
		done = append(done, fmt.Sprintf("  %-14s %s", j.id, install.VersionChange(before, after)))
	}
	if len(done) > 0 {
		fmt.Println()
		fmt.Println(strings.Join(done, "\n"))
	}
	if len(done) > 0 && !update {
		// The CLI is installed whatever its config sync says.
		if err := syncAfterChange(store.Default(), sync); err != nil {
			fmt.Fprintln(os.Stderr, "swrm:", err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d failed", failed, len(ids))
	}
	return nil
}

type installJob struct {
	adapter       adapter.Adapter
	id, cmd, docs string
}

func newInstallJob(update bool, id string) (installJob, error) {
	a, ok := adapter.ByID(id)
	if !ok {
		return installJob{}, fmt.Errorf("no recipe for %q", id)
	}
	cmd, docs, err := install.Recipe(a, update)
	if err != nil {
		return installJob{}, err
	}
	return installJob{adapter: a, id: id, cmd: cmd, docs: docs}, nil
}

// runAlias handles `swrm alias [name] [--remove] [--force]` — installs a
// short shell alias for swrm inside a managed block in the user's rc.
func runAlias(args []string) error {
	name, remove, force := "", false, false
	for _, a := range args {
		switch {
		case a == "--remove" || a == "-r":
			remove = true
		case a == "--force" || a == "-f":
			force = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q", a)
		default:
			name = a
		}
	}

	if remove {
		st, changed, err := install.RemoveAlias(name)
		if err != nil {
			return err
		}
		if !changed {
			fmt.Printf("no swrm-managed alias in %s\n", st.Shell.RC)
			return nil
		}
		fmt.Printf("removed `%s` from %s — open a new shell or `source %s`\n",
			st.Name, st.Shell.RC, st.Shell.RC)
		return nil
	}

	st, err := install.AliasStatus(name)
	if err != nil {
		return err
	}
	switch {
	case st.Installed:
		fmt.Printf("`%s` already aliased to swrm in %s\n  %s\n", st.Name, st.Shell.RC, st.Line)
		return nil
	case st.Stale:
		fmt.Printf("updating the managed alias in %s\n", st.Shell.RC)
	case st.Conflict != "" && !force:
		fmt.Printf("%s\n", st.Conflict)
		if !confirm("shadow it with swrm anyway? [y/N] ") {
			return fmt.Errorf("aborted")
		}
		force = true
	default:
		fmt.Printf("add to %s (%s):\n\n  %s\n\n", st.Shell.RC, st.Shell.Name, st.Line)
		if !confirm("write it? [y/N] ") {
			return fmt.Errorf("aborted")
		}
	}

	st, changed, err := install.InstallAlias(name, force)
	if err != nil {
		return err
	}
	if !changed {
		fmt.Println("nothing to change")
		return nil
	}
	fmt.Printf("wrote %s — open a new shell or `source %s`, then `%s` runs swrm\n",
		st.Shell.RC, st.Shell.RC, st.Name)
	return nil
}

// runDoctor prints the health-check table. With --fix it applies the one
// remedy nearly every failing check already names — a sync pass — and
// reports what changed. Missing CLIs are never auto-installed: installing
// runs a vendor script and stays behind `swrm install`'s confirmation.
func runDoctor(args []string) error {
	opts, err := parseDoctorArgs(args)
	if err != nil {
		return err
	}
	fix := opts.Fix
	l := store.Default()
	if err := l.Init(); err != nil {
		return err
	}
	ctx := context.Background()
	checks := doctor.Run(ctx, l)
	var syncErr error

	if fix && syncWouldFix(checks) {
		out := os.Stdout
		if opts.JSON {
			out = os.Stderr
		}
		sctx, stop := interruptible()
		res, err := syncer.Run(sctx, l, appRegistry, syncer.Request{})
		stop()
		if syncErr = reportSync(out, res, err, false); syncErr != nil {
			syncErr = fmt.Errorf("--fix: %w", syncErr)
		}
		before := checks
		checks = doctor.Run(ctx, l)
		if !opts.JSON {
			for _, line := range fixedLines(before, checks) {
				fmt.Println(line)
			}
		}
	}

	if opts.JSON {
		if err := json.NewEncoder(os.Stdout).Encode(checks); err != nil {
			return err
		}
		return doctorResult(checks, syncErr)
	}

	warns := 0
	lastCLI := "-"
	for _, c := range checks {
		if c.Status == doctor.Warn {
			warns++
		}
		cli := cliLabel(c.CLI)
		if cli != lastCLI {
			fmt.Println()
			lastCLI = cli
		}
		fmt.Printf("  %s %-12s %-10s %s\n", c.Status.Symbol(), cli, c.Name, c.Detail)
	}
	fmt.Println()
	if err := doctorResult(checks, syncErr); err != nil {
		return err
	}
	if warns > 0 {
		fmt.Printf("%d warning(s)\n", warns)
		return nil
	}
	fmt.Println("all good")
	return nil
}

type doctorOptions struct {
	Fix  bool
	JSON bool
}

func parseDoctorArgs(args []string) (doctorOptions, error) {
	var o doctorOptions
	for _, a := range args {
		switch a {
		case "--fix":
			o.Fix = true
		case "--json":
			o.JSON = true
		default:
			return o, fmt.Errorf("unknown flag %q for swrm doctor — accepts --fix, --json", a)
		}
	}
	return o, nil
}

// doctorResult fails on a failing check and on the --fix sync's own error.
func doctorResult(checks []doctor.Check, syncErr error) error {
	err := failedChecks(checks)
	if err != nil && syncErr != nil {
		return fmt.Errorf("%w; %w", err, syncErr)
	}
	return cmp.Or(err, syncErr)
}

func failedChecks(checks []doctor.Check) error {
	fails := 0
	for _, c := range checks {
		if c.Status == doctor.Fail {
			fails++
		}
	}
	if fails > 0 {
		return fmt.Errorf("%d check(s) failing", fails)
	}
	return nil
}

// fixedLines reports checks whose status changed, matched by CLI and name
// (the nth check of a given pair against the nth) rather than by position:
// a CLI appearing or disappearing between runs shifts every index after it.
func fixedLines(before, after []doctor.Check) []string {
	type key struct {
		cli, name string
		n         int
	}
	seen := map[[2]string]int{}
	prev := map[key]doctor.Status{}
	for _, c := range before {
		k := [2]string{c.CLI, c.Name}
		prev[key{c.CLI, c.Name, seen[k]}] = c.Status
		seen[k]++
	}
	seen = map[[2]string]int{}
	var out []string
	for _, c := range after {
		k := [2]string{c.CLI, c.Name}
		old, ok := prev[key{c.CLI, c.Name, seen[k]}]
		seen[k]++
		if ok && old != c.Status {
			out = append(out, fmt.Sprintf("  fixed %-12s %-10s %s → %s",
				cliLabel(c.CLI), c.Name, old.Symbol(), c.Status.Symbol()))
		}
	}
	return out
}

func cliLabel(cli string) string {
	if cli == "" {
		return "system"
	}
	return cli
}

// syncWouldFix reports whether any failing check has a sync treatment —
// one pass repairs skills, rules and mcp together.
func syncWouldFix(checks []doctor.Check) bool {
	for _, c := range checks {
		if c.Status == doctor.OK || c.Status == doctor.Skip {
			continue
		}
		if c.Treatment == doctor.TreatmentSync {
			return true
		}
	}
	return false
}

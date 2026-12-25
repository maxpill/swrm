// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

// reportSync prints what a pass did, also when it failed, and returns why the
// command should exit non-zero.
func reportSync(w io.Writer, res syncer.Result, err error, dryRun bool) error {
	if err != nil {
		for _, line := range append(res.Lines, res.Notes...) {
			_, _ = fmt.Fprintln(w, line)
		}
		_ = syncErrors(res.SyncReport)
		switch {
		case errors.Is(err, context.Canceled):
			return errors.New("sync interrupted before every CLI was done — run `swrm sync` again to finish")
		case errors.Is(err, context.DeadlineExceeded):
			return errors.New("sync ran out of time before every CLI was done — run `swrm sync` again to finish")
		}
		return fmt.Errorf("sync: %w", err)
	}
	printSyncReport(w, res.SyncReport, dryRun)
	return syncErrors(res.SyncReport)
}

func printSyncReport(w io.Writer, rep store.SyncReport, dryRun bool) {
	say := func(a ...any) { _, _ = fmt.Fprintln(w, a...) }
	for _, line := range rep.Lines {
		say(line)
	}
	if len(rep.Lines) == 0 {
		if len(rep.Pending) == 0 && len(rep.Errs) == 0 {
			say("already in sync")
		} else {
			say("nothing to write")
		}
	}
	if len(rep.Notes) > 0 {
		say("\nnotes:")
	}
	for _, note := range rep.Notes {
		say(note)
	}
	if len(rep.Pending) > 0 {
		say(fmt.Sprintf("\n%d item(s) configured in a CLI but not in the store:", len(rep.Pending)))
		for _, it := range rep.Pending {
			say(fmt.Sprintf("  %-5s %-28s from %s", it.Kind, it.Name, it.Where()))
		}
		say("\nadopt them into the store (and into every other CLI) with:")
		say("  swrm sync --adopt")
	}
	for _, d := range rep.Diffs {
		say(fmt.Sprintf("\n%s %s", d.CLI, d.Kind))
		say(colorDiff(d.Text))
	}
	if dryRun {
		say("(dry run — nothing written)")
	}
}

// syncErrors prints a report's errors and fails when there were any, so a
// scripted sync does not exit 0 over one that did not happen.
func syncErrors(rep store.SyncReport) error {
	for _, e := range rep.Errs {
		fmt.Fprintf(os.Stderr, "swrm: %v\n", e)
	}
	if len(rep.Errs) > 0 {
		return fmt.Errorf("sync finished with %d error(s)", len(rep.Errs))
	}
	return nil
}

// syncAfterChange carries a store change to the CLIs: a store edit is only
// real once it reaches them. Without the opt-in it says how to.
func syncAfterChange(l store.Layout, mode syncMode) error {
	if mode != syncSkipped {
		req := syncer.Request{Trigger: syncer.Auto}
		if mode == syncForced {
			req.Trigger = syncer.Explicit
		}
		ctx, stop := interruptible()
		defer stop()
		res, err := syncer.Run(ctx, l, appRegistry, req)
		if err != nil || res.Ran {
			return reportSync(os.Stdout, res, err, false)
		}
	}
	fmt.Println("run swrm sync to write it to every CLI")
	return nil
}

// syncBeforeLaunch is the one sync a launching command runs. It comes before
// the launch env is prepared: that links an agy profile to the files it writes.
// Ctrl-C during it ends the command.
func syncBeforeLaunch() {
	ctx, stop := interruptible()
	defer stop()
	syncer.BeforeLaunch(ctx, store.Default(), appRegistry, func(s string) {
		fmt.Fprintln(os.Stderr, "swrm:", adapter.StripControls(s))
	})
	if ctx.Err() != nil {
		fatal(errors.New("interrupted — nothing was launched"))
	}
}

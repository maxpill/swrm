// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package syncer is the one entry to the store's sync engine: every command,
// screen and launch that syncs goes through it.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// Trigger is who wants a sync.
type Trigger int

const (
	// Explicit is a sync the user asked for.
	Explicit Trigger = iota
	// Auto is one swrm runs by itself, only once the user has opted in (Layout.AutoSync).
	Auto
)

// limit bounds a pass, so a held lock cannot hang it.
const limit = 2 * time.Minute

// launchLimit bounds the sync before a launch, version checks included.
const launchLimit = 3 * time.Second

// ErrManifest marks a manifest.toml that would not load: nothing was synced.
var ErrManifest = errors.New("manifest")

// Request is one pass. Adopt adds to what the manifest says.
type Request struct {
	Trigger   Trigger
	DryRun    bool
	Adopt     bool
	Reconcile bool
}

// Result is what a pass did. Ran is false for an Auto one without the opt-in.
type Result struct {
	store.SyncReport
	Ran bool
}

// Run runs one pass, which stops between two CLIs once ctx is done. The Result
// holds what was done even when it failed.
func Run(ctx context.Context, l store.Layout, reg adapter.Registry, req Request) (Result, error) {
	m, err := store.LoadManifest(l.ManifestPath())
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrManifest, err)
	}
	if req.Trigger == Auto && !l.AutoSync(m) {
		return Result{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	bin := config.SwrmBinary()
	if req.Trigger == Auto {
		bin = config.InstalledSwrm()
	}
	rep, err := l.Sync(ctx, store.SyncOptions{
		DryRun: req.DryRun, Adopt: req.Adopt, Reconcile: req.Reconcile,
		SwrmBinary: bin, Registry: reg, Homes: variant.SyncHomes,
	})
	return Result{SyncReport: rep, Ran: true}, err
}

// BeforeLaunch brings every CLI up to date before one starts. It never stops
// the launch: note gets one line when something changed or went wrong, else
// nothing. A dry run first would miss a pass that only moves baselines, and a
// stale one makes the next edit in a CLI read as a conflict.
func BeforeLaunch(ctx context.Context, l store.Layout, reg adapter.Registry, note func(string)) {
	ctx, cancel := context.WithTimeout(ctx, launchLimit)
	defer cancel()
	res, err := Run(ctx, l, reg, Request{Trigger: Auto})
	changes := len(res.Lines)
	if err == nil && len(res.Errs) > 0 {
		err = res.Errs[0]
		if more := len(res.Errs) - 1; more > 0 {
			err = fmt.Errorf("%w (and %d more)", err, more)
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
	case errors.Is(err, context.DeadlineExceeded):
		note(fmt.Sprintf("config sync did not finish within %s; starting anyway — `swrm sync` finishes it", launchLimit))
	case err != nil:
		note("config sync: " + strings.Join(strings.Fields(err.Error()), " ") + "; starting anyway")
	case changes == 1:
		note("config synced · 1 change")
	case changes > 1:
		note(fmt.Sprintf("config synced · %d changes", changes))
	}
}

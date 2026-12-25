// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/live"
	"github.com/maxpill/swrm/internal/session"
)

// liveRow is one running session with its title from the catalog.
type liveRow struct {
	adapter.LiveSession
	Title string `json:"title,omitempty"`
}

// runLive handles `swrm live [--json]` and `swrm live --notify=on|off`.
func runLive(args []string) error {
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--notify=on", "--notify=off":
			if len(args) > 1 {
				return fmt.Errorf("swrm live --notify sets the switch and lists nothing — run it alone")
			}
			return config.UpdateUIState(func(st *config.UIState) { st.NotifyOff = a == "--notify=off" })
		default:
			return fmt.Errorf("swrm live: unknown argument %q — accepts --json or --notify=on|off", a)
		}
	}
	ctx, cancel := interruptible()
	defer cancel()
	running, err := live.Read(ctx, adapter.All())
	if err != nil {
		if len(running) == 0 {
			return err
		}
		fmt.Fprintln(os.Stderr, "swrm:", err)
	}
	rows := titled(ctx, running)
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	if len(rows) == 0 {
		fmt.Println("no running sessions (claude and codex report theirs)")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		says := live.Says(r.LiveSession)
		if ago := live.Ago(r.LiveSession, time.Now()); ago != "" {
			says += " " + ago
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", says, live.Key(r.LiveSession),
			adapter.StripControls(live.Place(r.Cwd)), adapter.StripControls(r.Title))
	}
	return w.Flush()
}

// titled adds the catalog's titles, scanning once for sessions it has not seen.
func titled(ctx context.Context, running []adapter.LiveSession) []liveRow {
	cache, _ := session.Load(config.SessionCachePath())
	for _, s := range running {
		if cache.ByKey(live.Key(s)) == nil {
			warnScan(session.MergeScan(cache, cache.Scan(ctx, adapter.All())))
			break
		}
	}
	rows := make([]liveRow, len(running))
	for i, s := range running {
		rows[i] = liveRow{LiveSession: s}
		if known := cache.ByKey(live.Key(s)); known != nil {
			rows[i].Title = known.Title
		}
	}
	return rows
}

// runWatch handles `swrm watch`: it says when a session stops working, until
// ctrl-C.
func runWatch(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("swrm watch takes no arguments (got %q)", args)
	}
	ctx, cancel := interruptible()
	defer cancel()
	release, notifies := live.ClaimNotifier()
	switch {
	case notifies:
		defer release()
	default:
		fmt.Fprintln(os.Stderr, "swrm: another swrm already sends the notifications; this one only prints")
	}
	if !live.CanNotify() {
		fmt.Fprintln(os.Stderr, "swrm: notifications need macOS; changes are printed here")
	}
	fmt.Fprintln(os.Stderr, "watching claude and codex sessions · ctrl+c stops")
	var before map[string]adapter.LiveSession
	said := ""
	for {
		running, err := live.Read(ctx, adapter.All())
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if err.Error() != said {
				said = err.Error()
				fmt.Fprintln(os.Stderr, "swrm:", err)
			}
		} else {
			said = ""
			after := live.ByKey(running)
			for _, r := range titled(ctx, live.Finished(before, after)) {
				title, body := live.Notice(r.LiveSession, r.Title)
				fmt.Printf("%s  %s · %s\n", time.Now().Format("15:04"), title, body)
				if notifies {
					if err := live.Notify(ctx, title, body); err != nil && !errors.Is(err, context.Canceled) {
						fmt.Fprintln(os.Stderr, "swrm:", err)
					}
				}
			}
			before = after
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(live.Every):
		}
	}
}

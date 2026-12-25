// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
)

// loadCacheForWrite loads the session cache for a command that will Save it.
// A missing file is a fresh start. session.Load moves an unreadable one
// aside, because saving over it would destroy the pins, tags and trash flags
// it holds; if it is still in place the command fails instead.
func loadCacheForWrite(path string) (*session.Cache, error) {
	cache, err := session.Load(path)
	if err != nil && !os.IsNotExist(err) {
		if _, serr := os.Stat(path); serr == nil {
			return nil, fmt.Errorf("session cache %s is unreadable (%w) and could not be moved aside", path, err)
		}
		fmt.Fprintf(os.Stderr, "swrm: session cache was unreadable (%v); kept as %s and rebuilding\n", err, path+".corrupt-*")
	}
	return cache, nil
}

// resumeLast handles `swrm -`: the most recent session in the current project,
// because "carry on where I left off" nearly always means here. With none here
// it fails rather than changing into another project; --any asks for the
// newest session anywhere.
func resumeLast(args []string) error {
	anyProject := false
	for _, a := range args {
		switch a {
		case "--any", "-a":
			anyProject = true
		default:
			return fmt.Errorf("unknown flag %q for swrm - — only --any is accepted", a)
		}
	}

	cache, err := loadCacheForWrite(config.SessionCachePath())
	if err != nil {
		return err
	}
	ctx := context.Background()
	warnScan(session.MergeScan(cache, cache.Scan(ctx, adapter.All())))
	_ = cache.Save(config.SessionCachePath())

	var live []adapter.Session
	for _, s := range cache.Sessions {
		if m := cache.Meta[session.Key(s)]; m == nil || !m.Trashed {
			live = append(live, s)
		}
	}
	latest, scope := mostRecent(live), "most recent anywhere"
	if latest == nil {
		return fmt.Errorf("no sessions found for any CLI")
	}
	if !anyProject {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		if latest = mostRecentIn(live, cwd); latest == nil {
			return fmt.Errorf("no session found in %s — `swrm - --any` resumes the newest one anywhere", adapter.StripControls(cwd))
		}
		scope = "in this project"
	}
	a, ok := adapter.ByID(latest.CLI)
	if !ok {
		return fmt.Errorf("no adapter for %q", latest.CLI)
	}
	syncBeforeLaunch()
	spec, env, err := session.Resume(a, *latest)
	if err != nil {
		return err
	}
	guardEnv := env
	if guardEnv == nil {
		guardEnv = os.Environ()
	}
	runGuards(latest.CLI, guardEnv)
	// Say which one was chosen: resuming the wrong conversation is confusing in
	// a way that costs more than one line of output.
	fmt.Printf("→ %s %v (in %s · %s)\n", spec.Cmd, spec.Args, adapter.StripControls(spec.Dir), scope)
	if env != nil {
		return launch.ExecEnv(spec, env)
	}
	execSpec(spec)
	return nil
}

// mostRecentIn returns the newest session whose working directory is dir or
// something beneath it. Failing that it takes the session from the nearest
// ancestor, so a subdirectory still finds its project's sessions — but a
// session started in ~ does not claim every project below it while a closer
// one exists.
func mostRecentIn(sessions []adapter.Session, dir string) *adapter.Session {
	if best := newestWhere(sessions, func(s adapter.Session) bool { return underDir(s.Cwd, dir) }); best != nil {
		return best
	}
	nearest := ""
	for _, s := range sessions {
		if underDir(dir, s.Cwd) && len(s.Cwd) > len(nearest) {
			nearest = s.Cwd
		}
	}
	if nearest == "" {
		return nil
	}
	return newestWhere(sessions, func(s adapter.Session) bool { return config.RealPathKey(s.Cwd) == config.RealPathKey(nearest) })
}

func newestWhere(sessions []adapter.Session, keep func(adapter.Session) bool) *adapter.Session {
	var best *adapter.Session
	for i := range sessions {
		if !keep(sessions[i]) {
			continue
		}
		if best == nil || sessions[i].LastActiveAt.After(best.LastActiveAt) {
			best = &sessions[i]
		}
	}
	return best
}

// underDir reports whether path is root or lies beneath it, comparing whole
// path elements so /w/swrm-harden is not treated as being inside /w/swrm.
func underDir(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(config.RealPathKey(root), config.RealPathKey(path))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// listSessions rescans every CLI and prints the unified list — the
// non-interactive counterpart of the TUI, and its cache warmer.
func parseSessionsArgs(args []string) (asJSON bool, err error) {
	for _, a := range args {
		if a != "--json" {
			return false, fmt.Errorf("unknown flag %q for swrm sessions — accepts --json", a)
		}
		asJSON = true
	}
	return asJSON, nil
}

func listSessions(args []string) error {
	asJSON, err := parseSessionsArgs(args)
	if err != nil {
		return err
	}
	cache, err := loadCacheForWrite(config.SessionCachePath())
	if err != nil {
		return err
	}
	warnScan(session.MergeScan(cache, cache.Scan(context.Background(), adapter.All())))
	// The cache is an optimization. Failing to write it — read-only home,
	// full disk, bad permissions — must not throw away results we already
	// have; the next run just pays for a rescan.
	if err := cache.Save(config.SessionCachePath()); err != nil {
		fmt.Fprintf(os.Stderr, "swrm: could not cache the session list (%v); results below are still current\n", err)
	}
	if asJSON {
		out := cache.Sessions
		if out == nil {
			out = []adapter.Session{}
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	for _, s := range cache.Sessions {
		fmt.Printf("%s\t%s\t%s\t%s\n",
			session.Key(s), s.LastActiveAt.Local().Format("2006-01-02 15:04"), adapter.StripControls(s.Cwd), adapter.StripControls(s.Title))
	}
	return nil
}

func warnScan(errs []error) {
	for _, err := range errs {
		fmt.Fprintf(os.Stderr, "swrm: %v\n", err)
	}
}

func mostRecent(sessions []adapter.Session) *adapter.Session {
	var best *adapter.Session
	for i := range sessions {
		if best == nil || sessions[i].LastActiveAt.After(best.LastActiveAt) {
			best = &sessions[i]
		}
	}
	return best
}

func execSpec(spec process.Spec) {
	if err := launch.Exec(spec); err != nil {
		fatal(err)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

const (
	turnsProbe = "select thread_id, status, started_at, completed_at, rollout_ordinal from thread_turns limit 0"
	// A thread no terminal claims (Codex Desktop, or a killed run whose last
	// turn stays inProgress for good) counts as running only while it is written.
	unclaimedFresh = 10 * time.Minute
)

var threadID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// notSessions are the codex subcommands that run no conversation.
var notSessions = []string{"exec", "app-server", "mcp-server", "mcp", "login", "logout", "completion", "update", "debug", "delete", "archive", "features", "cloud", "apply"}

// codexProc is a terminal running codex; thread is set when it was told which
// thread to resume.
type codexProc struct {
	adapter.Process
	thread, cwd string
}

func codexProcs(procs []adapter.Process) []codexProc {
	var out []codexProc
	for _, p := range procs {
		f := strings.Fields(p.Command)
		if p.TTY == "" || len(f) == 0 || filepath.Base(f[0]) != "codex" || len(f) > 1 && slices.Contains(notSessions, f[1]) {
			continue
		}
		c := codexProc{Process: p}
		if i := slices.Index(f, "resume"); i > 0 {
			if j := slices.IndexFunc(f[i:], threadID.MatchString); j > 0 {
				c.thread = f[i+j]
			}
		}
		out = append(out, c)
	}
	return out
}

type liveThread struct {
	id, home, cwd    string
	created, updated time.Time
}

// Live implements adapter.LiveProber. Codex records a turn's state but not the
// process showing it, nor that it waits for an approval: that reads as working.
func (a *Adapter) Live(ctx context.Context, procs []adapter.Process) ([]adapter.LiveSession, error) {
	running := codexProcs(procs)
	homes := []string{a.Home}
	if a.otherHome != "" {
		homes = append(homes, a.otherHome)
	}
	accounts := map[string]string{}
	var errs []error
	if store, err := variant.Load(); err != nil {
		errs = append(errs, err)
	} else {
		for _, p := range store.ForCLI("codex") {
			if p.Home == "" {
				continue
			}
			accounts[p.Home] = p.Name
			if !slices.Contains(homes, p.Home) {
				homes = append(homes, p.Home)
			}
		}
	}
	since := time.Now().Add(-unclaimedFresh)
	var resumed []string
	for _, p := range running {
		if p.thread != "" {
			resumed = append(resumed, p.thread)
		} else if p.Start.Before(since) {
			since = p.Start
		}
	}
	var threads []liveThread
	for _, h := range homes {
		ts, err := recentThreads(ctx, h, since, resumed)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		threads = append(threads, ts...)
	}
	if slices.ContainsFunc(running, func(p codexProc) bool { return p.thread == "" }) {
		workDirs(ctx, running)
	}
	claimed := claim(running, threads)
	fresh := time.Now().Add(-unclaimedFresh)
	var out []adapter.LiveSession
	for _, h := range homes {
		var db *sql.DB
		for _, t := range threads {
			p, ok := claimed[t.id]
			if t.home != h || !ok && t.updated.Before(fresh) {
				continue
			}
			if db == nil {
				var err error
				if db, err = openDB(filepath.Join(h, threadHistoryDB), turnsProbe); err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						errs = append(errs, err)
					}
					break
				}
			}
			state, at, err := lastTurn(ctx, db, t.id, p.Start)
			if err != nil {
				errs = append(errs, err)
				break
			}
			if !ok && state != adapter.LiveWorking {
				continue
			}
			out = append(out, adapter.LiveSession{CLI: "codex", ID: t.id, Cwd: t.cwd, Account: accounts[h],
				State: state, Since: at, PID: p.PID, TTY: p.TTY})
		}
		if db != nil {
			_ = db.Close()
		}
	}
	return out, errors.Join(errs...)
}

// claim pairs each terminal with the thread it shows: the one it resumed, else
// the newest started in its folder since it opened. Two terminals that could
// both have started a thread claim nothing.
func claim(running []codexProc, threads []liveThread) map[string]codexProc {
	out := map[string]codexProc{}
	for _, p := range running {
		if p.thread != "" {
			out[p.thread] = p
		}
	}
	could := func(p codexProc, t liveThread) bool {
		return p.thread == "" && p.cwd != "" && p.cwd == t.cwd && !t.created.Before(p.Start)
	}
	for _, p := range running {
		var newest *liveThread
		for i, t := range threads {
			if _, taken := out[t.id]; taken || !could(p, t) {
				continue
			}
			if newest == nil || t.created.After(newest.created) {
				newest = &threads[i]
			}
		}
		if newest == nil {
			continue
		}
		rivals := 0
		for _, q := range running {
			if could(q, *newest) {
				rivals++
			}
		}
		if rivals == 1 {
			out[newest.id] = p
		}
	}
	return out
}

// recentThreads lists a home's threads written since, plus the resumed ones;
// sub-agent, archived and headless threads are left out.
func recentThreads(ctx context.Context, home string, since time.Time, resumed []string) ([]liveThread, error) {
	db, err := openDB(filepath.Join(home, stateDB), "select id, cwd, source, archived, created_at_ms, updated_at_ms from threads limit 0")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	args := []any{since.UnixMilli()}
	for _, id := range resumed {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `select id, coalesce(cwd, ''), coalesce(source, ''), coalesce(created_at_ms, created_at * 1000), coalesce(updated_at_ms, updated_at * 1000)
		from threads where archived = 0 and (coalesce(updated_at_ms, updated_at * 1000) >= ? or id in (?`+strings.Repeat(", ?", len(resumed))+`))`, append(args, "")...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []liveThread
	for rows.Next() {
		t := liveThread{home: home}
		var source string
		var created, updated int64
		if err := rows.Scan(&t.id, &t.cwd, &source, &created, &updated); err != nil {
			return nil, err
		}
		if source == "exec" || isSubagent(json.RawMessage(source)) {
			continue
		}
		t.created, t.updated = time.UnixMilli(created), time.UnixMilli(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

// lastTurn is the state of a thread's newest turn and when it began. A turn
// still inProgress from before the process started was cut off.
func lastTurn(ctx context.Context, db *sql.DB, id string, procStart time.Time) (adapter.LiveState, time.Time, error) {
	var status string
	var started, completed int64
	err := db.QueryRowContext(ctx, `select status, coalesce(started_at, 0), coalesce(completed_at, 0) from thread_turns
		where thread_id = ? order by rollout_ordinal desc limit 1`, id).Scan(&status, &started, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return adapter.LiveIdle, procStart, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	begin, end := adapter.SaneTime(time.Unix(started, 0)), adapter.SaneTime(time.Unix(completed, 0))
	switch status {
	case "inProgress":
		if begin.Before(procStart.Add(-time.Second)) {
			return adapter.LiveIdle, begin, nil
		}
		return adapter.LiveWorking, begin, nil
	case "failed":
		return adapter.LiveFailed, end, nil
	case "completed", "interrupted":
		return adapter.LiveIdle, end, nil
	}
	return adapter.LiveUnknown, begin, nil
}

// workDirs fills in the folder of every process that did not name its thread.
var workDirs = func(ctx context.Context, running []codexProc) {
	var pids []string
	for i, p := range running {
		if p.thread != "" {
			continue
		}
		if dir, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(p.PID), "cwd")); err == nil {
			running[i].cwd = dir
			continue
		}
		pids = append(pids, strconv.Itoa(p.PID))
	}
	if len(pids) == 0 {
		return
	}
	// lsof exits 1 when one of the pids has gone; what it printed still holds.
	out, _ := adapter.Output(exec.CommandContext(ctx, "lsof", "-a", "-d", "cwd", "-p", strings.Join(pids, ","), "-Fpn"))
	pid := 0
	for _, l := range strings.Split(string(out), "\n") {
		if rest, ok := strings.CutPrefix(l, "p"); ok {
			pid, _ = strconv.Atoi(rest)
		} else if dir, ok := strings.CutPrefix(l, "n"); ok {
			for i := range running {
				if running[i].PID == pid {
					running[i].cwd = dir
				}
			}
		}
	}
}

var _ adapter.LiveProber = (*Adapter)(nil)

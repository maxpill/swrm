// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

const (
	idA = "01a29897-82bb-79b2-8930-0664dbaa1b1c"
	idB = "01a29d46-c28c-71a3-835a-5563785aecdb"
	idC = "01a29d3c-91e9-7d73-a9a4-ba2cddf27d0e"
	idE = "01a29d5c-0799-7f22-871f-ea0c213e13ef"
	idD = "01a15adf-711c-7992-85db-187c286cb5d3"
)

type turnFix struct {
	id, cwd, source, status string
	created, started        time.Time
	updated                 time.Time
}

func liveHome(t *testing.T, turns ...turnFix) *Adapter {
	t.Helper()
	home := t.TempDir()
	st := execSQL(t, filepath.Join(home, stateDB), `create table threads (id text, cwd text, source text, archived integer default 0,
		created_at integer default 0, updated_at integer default 0, created_at_ms integer, updated_at_ms integer)`)
	hist := execSQL(t, filepath.Join(home, threadHistoryDB), `create table thread_turns (thread_id text, status text, started_at integer, completed_at integer, rollout_ordinal integer)`)
	for _, f := range turns {
		if _, err := st.Exec(`insert into threads (id, cwd, source, created_at_ms, updated_at_ms) values (?, ?, ?, ?, ?)`, f.id, f.cwd, f.source, f.created.UnixMilli(), f.updated.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := hist.Exec(`insert into thread_turns values (?, 'completed', 1, 2, 1), (?, ?, ?, ?, 2)`, f.id, f.id, f.status, f.started.Unix(), f.started.Add(time.Second).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	return &Adapter{Home: home}
}

func stubDirs(t *testing.T, dirs map[int]string) {
	t.Helper()
	old := workDirs
	workDirs = func(_ context.Context, ps []codexProc) {
		for i := range ps {
			ps[i].cwd = dirs[ps[i].PID]
		}
	}
	t.Cleanup(func() { workDirs = old })
}

func liveByID(t *testing.T, a *Adapter, procs []adapter.Process) map[string]adapter.LiveSession {
	t.Helper()
	got, err := a.Live(t.Context(), procs)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]adapter.LiveSession{}
	for _, s := range got {
		out[s.ID] = s
	}
	return out
}

func TestLiveMapsTerminalsToThreads(t *testing.T) {
	now := time.Now()
	open := now.Add(-time.Hour)
	a := liveHome(t,
		turnFix{id: idA, cwd: "/w/a", source: "cli", status: "inProgress", created: open.Add(-24 * time.Hour), started: now.Add(-time.Minute), updated: now},
		turnFix{id: idB, cwd: "/w/b", source: "cli", status: "failed", created: open.Add(time.Minute), started: now.Add(-time.Minute), updated: now},
		turnFix{id: idC, cwd: "/w/b", source: `{"subagent":{"other":"guardian"}}`, status: "inProgress", created: now, started: now, updated: now},
		turnFix{id: idE, cwd: "/w/e", source: "exec", status: "inProgress", created: now, started: now, updated: now},
		// Killed months ago: its turn stays inProgress for good.
		turnFix{id: idD, cwd: "/w/d", source: "cli", status: "inProgress", created: open.Add(-60 * 24 * time.Hour), started: open.Add(-60 * 24 * time.Hour), updated: open.Add(-60 * 24 * time.Hour)},
	)
	stubDirs(t, map[int]string{11: "/w/b"})
	got := liveByID(t, a, []adapter.Process{
		{PID: 10, TTY: "/dev/ttys1", Start: open, Command: "/opt/bin/codex -m gpt resume " + idA},
		{PID: 11, TTY: "/dev/ttys2", Start: open, Command: "codex fork " + idA},
		{PID: 12, Start: open, Command: "/x/codex app-server --listen unix://"},
	})
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if s := got[idA]; s.State != adapter.LiveWorking || s.PID != 10 || s.TTY != "/dev/ttys1" {
		t.Errorf("resumed thread = %+v", s)
	}
	if s := got[idB]; s.State != adapter.LiveFailed || s.PID != 11 {
		t.Errorf("forked thread = %+v", s)
	}
}

func TestLiveTurnFromBeforeTheProcessIsNotRunning(t *testing.T) {
	now := time.Now()
	a := liveHome(t, turnFix{id: idA, cwd: "/w", source: "cli", status: "inProgress", created: now.Add(-48 * time.Hour), started: now.Add(-24 * time.Hour), updated: now.Add(-24 * time.Hour)})
	got := liveByID(t, a, []adapter.Process{{PID: 1, TTY: "/dev/ttys1", Start: now.Add(-time.Minute), Command: "codex resume " + idA}})
	if s := got[idA]; s.State != adapter.LiveIdle {
		t.Errorf("cut-off turn = %+v", s)
	}
}

func TestLiveAmbiguousTerminalsClaimNothing(t *testing.T) {
	now := time.Now()
	open := now.Add(-time.Hour)
	a := liveHome(t, turnFix{id: idA, cwd: "/w", source: "cli", status: "inProgress", created: now.Add(-time.Minute), started: now.Add(-time.Minute), updated: now})
	stubDirs(t, map[int]string{1: "/w", 2: "/w"})
	got := liveByID(t, a, []adapter.Process{
		{PID: 1, TTY: "/dev/ttys1", Start: open, Command: "codex"}, {PID: 2, TTY: "/dev/ttys2", Start: open, Command: "codex"},
	})
	if s, ok := got[idA]; !ok || s.State != adapter.LiveWorking || s.TTY != "" {
		t.Errorf("%+v, want it working in an unknown terminal", got)
	}
}

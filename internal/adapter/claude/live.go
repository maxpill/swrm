// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

// liveRecord is <home>/sessions/<pid>.json, which Claude Code keeps while a
// session runs (read from 2.1.355). A killed one leaves its file behind.
type liveRecord struct {
	PID             int    `json:"pid"`
	SessionID       string `json:"sessionId"`
	Cwd             string `json:"cwd"`
	ProcStart       string `json:"procStart"`
	StartedAt       int64  `json:"startedAt"`
	Status          string `json:"status"`
	Entrypoint      string `json:"entrypoint"`
	WaitingFor      string `json:"waitingFor"`
	StatusUpdatedAt int64  `json:"statusUpdatedAt"`
}

const (
	startSlack   = 2 * time.Second
	startupSlack = 2 * time.Minute
)

// startedAs reports whether the record was written by this process rather than
// an earlier one with its pid. Off macOS procStart is not a date; the session's
// own start, shortly after the process's, stands in.
func (r liveRecord) startedAs(p adapter.Process) bool {
	if t, err := adapter.ParseStart(r.ProcStart); err == nil {
		return t.Sub(p.Start).Abs() <= startSlack
	}
	after := time.UnixMilli(r.StartedAt).Sub(p.Start)
	return after >= -startSlack && after <= startupSlack
}

func liveState(status string) adapter.LiveState {
	switch status {
	case "busy":
		return adapter.LiveWorking
	case "waiting":
		return adapter.LiveWaiting
	case "idle":
		return adapter.LiveIdle
	}
	return adapter.LiveUnknown
}

// Live implements adapter.LiveProber.
func (a *Adapter) Live(ctx context.Context, procs []adapter.Process) ([]adapter.LiveSession, error) {
	homes := []string{a.Home}
	if a.otherHome != "" {
		homes = append(homes, a.otherHome)
	}
	accounts := map[string]string{}
	store, err := variant.Load()
	var errs []error
	if err != nil {
		errs = append(errs, err)
	} else {
		accounts = profileByHome(store, "claude")
		for h := range accounts {
			if !slices.Contains(homes, h) {
				homes = append(homes, h)
			}
		}
	}
	byPID := make(map[int]adapter.Process, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	var out []adapter.LiveSession
	for _, h := range homes {
		dir := filepath.Join(h, "sessions")
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// The .key files beside the records are Claude's own secrets.
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			var r liveRecord
			if err != nil || json.Unmarshal(data, &r) != nil || r.SessionID == "" {
				continue // removed or half-written this moment; the next read has it
			}
			if r.Entrypoint == "sdk-cli" { // claude -p: a task nobody sits at
				continue
			}
			p, ok := byPID[r.PID]
			if !ok || !r.startedAs(p) {
				continue
			}
			s := adapter.LiveSession{CLI: "claude", ID: r.SessionID, Cwd: r.Cwd, Account: accounts[h],
				State: liveState(r.Status), PID: r.PID, TTY: p.TTY}
			if s.State == adapter.LiveWaiting {
				s.Reason = r.WaitingFor
			}
			if r.StatusUpdatedAt > 0 {
				s.Since = adapter.SaneTime(time.UnixMilli(r.StatusUpdatedAt))
			}
			out = append(out, s)
		}
	}
	return out, errors.Join(errs...)
}

var _ adapter.LiveProber = (*Adapter)(nil)

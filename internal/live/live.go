// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package live reads which sessions are running now and what they are doing.
package live

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/race"
)

// Timeout bounds one read, and Every is how often a watcher reads.
const (
	Timeout = 5 * time.Second
	Every   = 3 * time.Second
	// quietTurn is a turn too short to have been left alone: its end is no news.
	quietTurn = 10 * time.Second
)

var order = []adapter.LiveState{adapter.LiveWaiting, adapter.LiveFailed, adapter.LiveWorking, adapter.LiveUnknown, adapter.LiveIdle}

// Read asks every adapter that can tell for its running sessions, those that
// wait on the user first. What could be read is returned beside the error.
func Read(ctx context.Context, adapters []adapter.Adapter) ([]adapter.LiveSession, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	procs, err := adapter.Processes(ctx)
	if err != nil {
		return nil, err
	}
	return read(ctx, adapters, procs)
}

func read(ctx context.Context, adapters []adapter.Adapter, procs []adapter.Process) ([]adapter.LiveSession, error) {
	var wg sync.WaitGroup
	found := make([][]adapter.LiveSession, len(adapters))
	errs := make([]error, len(adapters))
	for i, a := range adapters {
		p, ok := a.(adapter.LiveProber)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errs[i] = fmt.Errorf("%s: live sessions: %v", a.Info().ID, r)
				}
			}()
			ss, err := p.Live(ctx, procs)
			if err != nil {
				err = fmt.Errorf("%s: %w", a.Info().ID, err)
			}
			found[i], errs[i] = ss, err
		}()
	}
	wg.Wait()
	out := slices.Concat(found...)
	slices.SortStableFunc(out, func(x, y adapter.LiveSession) int {
		if d := slices.Index(order, x.State) - slices.Index(order, y.State); d != 0 {
			return d
		}
		if d := y.Since.Compare(x.Since); d != 0 {
			return d
		}
		return strings.Compare(Key(x), Key(y))
	})
	return out, errors.Join(errs...)
}

// Key is the session's key in the catalog (session.Key).
func Key(s adapter.LiveSession) string { return s.CLI + "/" + s.ID }

// ByKey indexes sessions; one open in two terminals keeps the first.
func ByKey(ss []adapter.LiveSession) map[string]adapter.LiveSession {
	out := make(map[string]adapter.LiveSession, len(ss))
	for _, s := range ss {
		if _, dup := out[Key(s)]; !dup {
			out[Key(s)] = s
		}
	}
	return out
}

// Finished lists the sessions that stopped working between two reads and need
// the user: one that asks or failed always, one that is done only after a turn
// long enough to have looked away from.
func Finished(before, after map[string]adapter.LiveSession) []adapter.LiveSession {
	var out []adapter.LiveSession
	for k, now := range after {
		was, ok := before[k]
		if !ok || was.State != adapter.LiveWorking {
			continue
		}
		switch now.State {
		case adapter.LiveWaiting, adapter.LiveFailed:
			out = append(out, now)
		case adapter.LiveIdle:
			if was.Since.IsZero() || now.Since.Sub(was.Since) >= quietTurn {
				out = append(out, now)
			}
		}
	}
	slices.SortFunc(out, func(a, b adapter.LiveSession) int { return strings.Compare(Key(a), Key(b)) })
	return out
}

// Says is a state in the user's words.
func Says(s adapter.LiveSession) string {
	switch s.State {
	case adapter.LiveWaiting:
		return "needs you"
	case adapter.LiveIdle:
		return "done"
	case adapter.LiveUnknown:
		return "open"
	}
	return string(s.State)
}

// Notice is the notification for a session that stopped working.
func Notice(s adapter.LiveSession, title string) (head, body string) {
	head = s.CLI + " " + Says(s)
	if dir := Place(s.Cwd); dir != "" {
		head += " · " + dir
	}
	if title == "" {
		title = s.ID
	}
	if s.Reason != "" {
		title += " — " + s.Reason
	}
	clean := func(t string) string { return strings.Join(strings.Fields(adapter.StripControls(t)), " ") }
	return clean(head), clean(title)
}

// Place is what to call the folder a session runs in: its race, or its name.
func Place(cwd string) string {
	if id := race.IDIn(race.Dir(), cwd); id != "" {
		return "race " + id
	}
	if dir := filepath.Base(cwd); dir != "." && dir != "/" {
		return dir
	}
	return ""
}

// ClaimNotifier makes this process the one that notifies, so a second swrm does
// not say everything twice. False means another one already does.
func ClaimNotifier() (release func(), ok bool) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	release, err := filelock.Acquire(ctx, filepath.Join(config.Home(), "state", "notify.lock"))
	return release, err == nil
}

// CanNotify reports whether Notify reaches the user here.
func CanNotify() bool { return runtime.GOOS == "darwin" }

// Notify posts one macOS notification. The script goes on stdin: a title in
// argv is readable by every process.
func Notify(ctx context.Context, title, body string) error {
	if !CanNotify() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "osascript")
	cmd.Stdin = strings.NewReader("display notification " + quote(body) + " with title " + quote(title))
	if out, err := adapter.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("notification: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// Ago is how long a session has been in its state, "" when unrecorded.
func Ago(s adapter.LiveSession, now time.Time) string {
	if s.Since.IsZero() {
		return ""
	}
	switch d := max(0, now.Sub(s.Since)); {
	case d < time.Minute:
		return strconv.Itoa(int(d.Seconds())) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h"
	default:
		return strconv.Itoa(int(d.Hours()/24)) + "d"
	}
}

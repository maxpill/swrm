// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// An import that stored the session and then failed, or was cancelled, must
// not leave it behind: nobody else knows its id.
func TestSeedRemovesASessionWhoseImportFailedLate(t *testing.T) {
	for _, version := range []string{"1.19.6", "2.5.1"} {
		for _, after := range []string{"exit 1", "exec sleep 60"} {
			t.Run(version+" "+after, func(t *testing.T) {
				a := fixtureAdapter(t)
				t.Setenv("SWRM_FAKE_OPENCODE_VERSION", version)
				dir := t.TempDir()
				stored := filepath.Join(dir, "stored")
				wrapper := filepath.Join(dir, "opencode")
				writeFile(t, wrapper, "#!/bin/sh\ncase \"$1 $2\" in *import*) "+a.Bin+" \"$@\" >/dev/null && touch "+stored+"; "+after+";; esac\nexec "+a.Bin+" \"$@\"\n")
				if err := os.Chmod(wrapper, 0o755); err != nil {
					t.Fatal(err)
				}
				a.Bin = wrapper
				before := len(sessionIDs(a.DataDir))

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if after != "exit 1" {
					go func() {
						for {
							if _, err := os.Stat(stored); err == nil {
								cancel()
								return
							}
							time.Sleep(5 * time.Millisecond)
						}
					}()
				}
				_, err := a.Seed(ctx, adapter.SeedRequest{Cwd: t.TempDir(), Title: "t", Version: version,
					Turns: []adapter.SeedTurn{{User: true, Text: "Handoff from X: t"}, {Text: "ok"}}})
				if err == nil {
					t.Fatal("Seed reported success")
				}
				if _, err := os.Stat(stored); err != nil {
					t.Fatal("the fixture never imported anything")
				}
				if n := len(sessionIDs(a.DataDir)); n != before {
					t.Errorf("%d sessions, want %d: the failed import left one behind", n, before)
				}
			})
		}
	}
}

// OpenCode's background server inherits the CLI's pipes. Every call swrm waits
// on has to return once the CLI exits, not when that server does.
func TestCallsReturnWhileABackgroundChildHoldsThePipe(t *testing.T) {
	a := fixtureAdapter(t)
	wrapper := filepath.Join(t.TempDir(), "opencode")
	writeFile(t, wrapper, "#!/bin/sh\ncase \"$1\" in --version) exec "+a.Bin+" \"$@\";; esac\n"+
		a.Bin+" \"$@\"\ncode=$?\nsleep 8 &\nexit $code\n")
	if err := os.Chmod(wrapper, 0o755); err != nil {
		t.Fatal(err)
	}
	a.Bin = wrapper
	ctx := context.Background()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("scan: %v, %d sessions", err, len(sessions))
	}
	timed := func(what string, f func() error) {
		t.Helper()
		start := time.Now()
		if err := f(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if d := time.Since(start); d > 6*time.Second {
			t.Errorf("%s returned after %v", what, d)
		}
	}
	var fork adapter.Session
	timed("fork", func() (err error) { fork, err = a.Fork(ctx, sessions[0], "msg_asst1"); return err })
	timed("delete", func() error { return a.Delete(ctx, fork) })
	var seeded adapter.Session
	timed("seed", func() (err error) {
		seeded, err = a.Seed(ctx, adapter.SeedRequest{Cwd: t.TempDir(), Title: "t",
			Turns: []adapter.SeedTurn{{User: true, Text: "Handoff from X: t"}, {Text: "ok"}}})
		return err
	})
	timed("unseed", func() error { return a.Unseed(ctx, seeded, nil) })
}

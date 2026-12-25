// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/filelock"
)

// Ctrl-C while a store write waits for the sync lock ends the command with a
// message and exit 1, not death by SIGINT halfway through a CLI.
func TestCtrlCWhileWaitingForTheSyncLockStopsCleanly(t *testing.T) {
	h := newHome(t)
	bundle := h.path("bundle.json")
	h.mustRun("config", "export", "-o", bundle, "--yes")

	for _, args := range [][]string{
		{"sync"},
		{"config", "import", bundle, "--yes"},
	} {
		t.Run(args[0], func(t *testing.T) {
			release, err := filelock.Acquire(context.Background(), h.path(".config", "swrm", "store", ".sync.lock"))
			if err != nil {
				t.Fatal(err)
			}
			defer release()

			bin, err := swrmBinary()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, args...)
			cmd.Env, cmd.Dir = h.env(), h.Root
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()

			time.Sleep(time.Second)
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatalf("swrm %v exited 0 after ctrl-C", args)
				}
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("swrm %v still running 10s after ctrl-C", args)
			}
			ws := cmd.ProcessState.Sys().(syscall.WaitStatus)
			if ws.Signaled() || ws.ExitStatus() != 1 {
				t.Fatalf("swrm %v after ctrl-C: %v, want exit 1\nstderr: %s", args, cmd.ProcessState, stderr.String())
			}
			if !strings.Contains(stderr.String(), "interrupted") {
				t.Errorf("stderr does not say it was interrupted:\n%s", stderr.String())
			}
		})
	}
}

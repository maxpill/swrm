// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// holdingScript prints, leaves a child holding stdout and stderr, then runs tail.
func holdingScript(t *testing.T, tail string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho done\nsleep 8 &\n"+tail+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOutputReturnsWhileAChildHoldsThePipe(t *testing.T) {
	for name, run := range map[string]func(*exec.Cmd) ([]byte, error){"Output": Output, "CombinedOutput": CombinedOutput} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			out, err := run(exec.CommandContext(context.Background(), holdingScript(t, "exit 0")))
			if err != nil || string(out) != "done\n" {
				t.Fatalf("got %q, %v", out, err)
			}
			if d := time.Since(start); d > 4*time.Second {
				t.Errorf("returned after %v", d)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			start = time.Now()
			if _, err := run(exec.CommandContext(ctx, holdingScript(t, "sleep 8"))); err == nil {
				t.Error("a cancelled run reported success")
			}
			if d := time.Since(start); d > 4*time.Second {
				t.Errorf("returned %v after the cancel", d)
			}
		})
	}
}

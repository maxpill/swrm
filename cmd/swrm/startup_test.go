// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// startupBudget is the promise swrm makes: launching it is not something you
// wait for. The real risk is a package-level initializer — chroma
// is heavy, and an `init()` or a package var that builds a renderer
// would land on every invocation, including `swrm version` and every
// passthrough launch.
const startupBudget = 60 * time.Millisecond

func TestStartupStaysUnderBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := filepath.Join(t.TempDir(), "swrm")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}

	// Warm the page cache, then take the best of several runs — we're
	// measuring the floor, not the machine's current mood.
	_ = exec.Command(bin, "version").Run()
	best := time.Hour
	for range 5 {
		start := time.Now()
		if err := exec.Command(bin, "version").Run(); err != nil {
			t.Fatalf("swrm version failed: %v", err)
		}
		best = min(best, time.Since(start))
	}
	if best > startupBudget {
		t.Errorf("startup took %v, budget %v — something heavy moved onto the "+
			"startup path (check for new package-level initializers)", best, startupBudget)
	}
	t.Logf("startup: %v", best)
}

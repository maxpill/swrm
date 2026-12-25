// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"os/signal"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) {
	// Run as a vendor CLI by a test: never the suite again; a login reports whether SIGINT arrived ignored.
	if probe := os.Getenv("SWRM_TEST_SIGINT_PROBE"); probe != "" {
		if slices.Equal(os.Args[1:], []string{"auth", "login"}) {
			state := "default"
			if signal.Ignored(os.Interrupt) {
				state = "ignored"
			}
			_ = os.WriteFile(probe, []byte(state), 0o600)
		}
		os.Exit(0)
	}
	os.Exit(testenv.Run(m))
}

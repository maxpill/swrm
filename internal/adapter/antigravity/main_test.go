// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/testenv"
)

// TestMain points swrm's config home at an empty dir: listing also scans
// account-profile homes, and the developer's real profiles must never leak in.
func TestMain(m *testing.M) {
	cleanup := testenv.Isolate()
	dir, err := os.MkdirTemp("", "swrm-home-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("SWRM_HOME", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	cleanup()
	os.Exit(code)
}

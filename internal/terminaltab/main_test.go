// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package terminaltab

import (
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/testenv"
)

// A test whose fake opener "succeeds" never runs its launcher; keep those out
// of the developer's real temp dir.
func TestMain(m *testing.M) {
	cleanup := testenv.Isolate()
	dir, err := os.MkdirTemp("", "swrm-terminaltab-test-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("TMPDIR", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	cleanup()
	os.Exit(code)
}

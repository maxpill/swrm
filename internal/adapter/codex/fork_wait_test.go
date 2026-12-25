// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// A child codex leaves holding its pipe must not keep Delete waiting.
func TestDeleteReturnsWhileAChildHoldsThePipe(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho deleted\nsleep 8 &\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	if err := (&Adapter{Home: t.TempDir()}).Delete(context.Background(), adapter.Session{CLI: "codex", ID: "x"}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("Delete returned after %v", d)
	}
}

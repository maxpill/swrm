// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/trash"
)

// Ctrl-C during a purge stops before the next session, never inside one.
func TestTrashPurgeStopsBetweenSessionsWhenInterrupted(t *testing.T) {
	t.Setenv("SWRM_HOME", filepath.Join(t.TempDir(), "swrm"))
	dir := t.TempDir()
	var doomed []trash.Entry
	for _, id := range []string{"a", "b"} {
		path := filepath.Join(dir, id+".jsonl")
		if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		e, err := trash.Move(adapter.Session{CLI: "fake", ID: id, SourcePath: path, LastActiveAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		doomed = append(doomed, e)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	removed, err := purgeEntries(ctx, doomed)
	if err == nil || len(removed) != 0 {
		t.Fatalf("interrupted purge removed %d, err %v; want 0 and an error", len(removed), err)
	}
	if all, _ := trash.List(); len(all) != 2 {
		t.Fatalf("trash holds %d after an interrupted purge, want 2", len(all))
	}

	removed, err = purgeEntries(context.Background(), doomed)
	if err != nil || len(removed) != 2 {
		t.Fatalf("purge removed %d, err %v; want 2", len(removed), err)
	}
}

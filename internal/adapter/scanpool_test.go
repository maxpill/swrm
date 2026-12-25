// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// writeFiles creates n files and returns their paths.
func writeFiles(t *testing.T, n int) []string {
	t.Helper()
	dir := t.TempDir()
	paths := make([]string, n)
	for i := range n {
		p := filepath.Join(dir, fmt.Sprintf("s%02d.jsonl", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("body %d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		paths[i] = p
	}
	return paths
}

// countingParse builds a parse func that records how many files it read.
func countingParse(calls *atomic.Int64) func(string, os.FileInfo, string) (Session, bool) {
	return func(path string, st os.FileInfo, fp string) (Session, bool) {
		calls.Add(1)
		return Session{
			CLI:          "test",
			ID:           filepath.Base(path),
			Title:        "parsed",
			LastActiveAt: st.ModTime(),
			SourcePath:   path,
			Fingerprint:  fp,
		}, true
	}
}

func knownFrom(sessions []Session) map[string]Session {
	known := make(map[string]Session, len(sessions))
	for _, s := range sessions {
		known[s.SourcePath] = s
	}
	return known
}

func TestScanFilesSkipsUnchangedFiles(t *testing.T) {
	files := writeFiles(t, 12)
	ctx := context.Background()

	var calls atomic.Int64
	first, _ := ScanFiles(ctx, files, nil, countingParse(&calls))
	if len(first) != len(files) {
		t.Fatalf("got %d sessions, want %d", len(first), len(files))
	}
	if calls.Load() != int64(len(files)) {
		t.Fatalf("cold scan parsed %d files, want %d", calls.Load(), len(files))
	}

	calls.Store(0)
	second, _ := ScanFiles(ctx, files, knownFrom(first), countingParse(&calls))
	if calls.Load() != 0 {
		t.Errorf("warm scan re-parsed %d files, want 0", calls.Load())
	}
	if len(second) != len(first) {
		t.Errorf("warm scan returned %d sessions, want %d", len(second), len(first))
	}
}

func TestScanFilesReparsesOnlyChangedFile(t *testing.T) {
	files := writeFiles(t, 8)
	ctx := context.Background()

	var calls atomic.Int64
	first, _ := ScanFiles(ctx, files, nil, countingParse(&calls))

	// Rewrite one file with a different size so the fingerprint moves.
	if err := os.WriteFile(files[3], []byte("a much longer body than before"), 0o644); err != nil {
		t.Fatal(err)
	}

	calls.Store(0)
	got, _ := ScanFiles(ctx, files, knownFrom(first), countingParse(&calls))
	if calls.Load() != 1 {
		t.Errorf("parsed %d files after touching one, want 1", calls.Load())
	}
	if len(got) != len(files) {
		t.Errorf("got %d sessions, want %d", len(got), len(files))
	}
}

// A stale fingerprint must not be trusted even when mtime is preserved —
// size is the other half of the fingerprint precisely for this case.
func TestScanFilesDetectsSameMtimeDifferentSize(t *testing.T) {
	files := writeFiles(t, 3)
	ctx := context.Background()
	var calls atomic.Int64
	first, _ := ScanFiles(ctx, files, nil, countingParse(&calls))

	st, err := os.Stat(files[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[1], []byte("grown"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(files[1], st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}

	calls.Store(0)
	_, _ = ScanFiles(ctx, files, knownFrom(first), countingParse(&calls))
	if calls.Load() != 1 {
		t.Errorf("size change with unchanged mtime went undetected (parsed %d)", calls.Load())
	}
}

func TestScanFilesDropsRejectedAndMissing(t *testing.T) {
	files := writeFiles(t, 6)
	files = append(files, filepath.Join(t.TempDir(), "gone.jsonl"))

	got, _ := ScanFiles(context.Background(), files, nil,
		func(path string, st os.FileInfo, fp string) (Session, bool) {
			// Reject every odd-indexed file by name.
			return Session{ID: filepath.Base(path), SourcePath: path}, filepath.Base(path) != "s01.jsonl"
		})
	if len(got) != 5 {
		t.Fatalf("got %d sessions, want 5 (one rejected, one missing)", len(got))
	}
	for _, s := range got {
		if s.ID == "" {
			t.Error("compaction left a zero-value session in the result")
		}
		if s.ID == "s01.jsonl" {
			t.Error("rejected session survived")
		}
	}
}

func TestScanFilesReturnsEveryFileUnderConcurrency(t *testing.T) {
	files := writeFiles(t, 200)
	got, _ := ScanFiles(context.Background(), files, nil,
		func(path string, st os.FileInfo, fp string) (Session, bool) {
			return Session{ID: filepath.Base(path), SourcePath: path}, true
		})
	if len(got) != len(files) {
		t.Fatalf("got %d sessions, want %d — a worker dropped results", len(got), len(files))
	}
	seen := map[string]bool{}
	for _, s := range got {
		if seen[s.ID] {
			t.Fatalf("duplicate session %s", s.ID)
		}
		seen[s.ID] = true
	}
}

func TestFinishListSortsNewestFirstAndLimits(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	in := []Session{
		{ID: "old", LastActiveAt: base},
		{ID: "new", LastActiveAt: base.Add(2 * time.Hour)},
		{ID: "mid", LastActiveAt: base.Add(time.Hour)},
	}
	got := FinishList(in, ListOpts{Limit: 2})
	if len(got) != 2 {
		t.Fatalf("Limit ignored: got %d", len(got))
	}
	if got[0].ID != "new" || got[1].ID != "mid" {
		t.Errorf("wrong order: %s, %s", got[0].ID, got[1].ID)
	}
}

// A cancelled scan must not look like a smaller history: callers replace the
// whole cached set with whatever comes back.
func TestScanFilesCancelledReturnsError(t *testing.T) {
	files := writeFiles(t, 20)
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int64
	got, err := ScanFiles(ctx, files, nil,
		func(path string, st os.FileInfo, fp string) (Session, bool) {
			if calls.Add(1) == 3 {
				cancel()
			}
			return Session{ID: filepath.Base(path), SourcePath: path}, true
		})
	if err == nil {
		t.Fatalf("cancelled scan returned %d sessions and no error", len(got))
	}
	if got != nil {
		t.Errorf("cancelled scan returned %d sessions, want none", len(got))
	}
}

// A parse that panics keeps the file's known entry, under no fingerprint so the
// next scan retries it, and the other files are still scanned.
func TestScanFilesRecoversParsePanic(t *testing.T) {
	files := writeFiles(t, 3)
	known := map[string]Session{files[1]: {CLI: "test", ID: "kept", SourcePath: files[1], Fingerprint: "stale"}}
	var calls atomic.Int64
	parse := countingParse(&calls)
	got, err := ScanFiles(context.Background(), files, known, func(path string, st os.FileInfo, fp string) (Session, bool) {
		if path == files[1] {
			panic("parser bug")
		}
		return parse(path, st, fp)
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, s := range got {
		ids[s.ID] = s.Fingerprint
	}
	if len(got) != 3 {
		t.Fatalf("got %d sessions, want 3: %v", len(got), ids)
	}
	if fp, ok := ids["kept"]; !ok || fp != "" {
		t.Errorf("panicked file: %v, want its known entry with no fingerprint", ids)
	}
}

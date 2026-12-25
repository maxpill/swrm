// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// benchCorpus writes n JSONL files of roughly realistic size so the pool is
// measured against parse work, not against an empty loop.
func benchCorpus(b *testing.B, n int) []string {
	b.Helper()
	dir := b.TempDir()
	body := strings.Repeat(`{"type":"user","message":{"role":"user","content":"hello world"}}`+"\n", 200)
	paths := make([]string, n)
	for i := range n {
		p := filepath.Join(dir, fmt.Sprintf("s%03d.jsonl", i))
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			b.Fatal(err)
		}
		paths[i] = p
	}
	return paths
}

func benchParse(path string, st os.FileInfo, fp string) (Session, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Session{}, false
	}
	return Session{
		CLI: "bench", ID: filepath.Base(path),
		Title:        fmt.Sprintf("%d bytes", len(data)),
		LastActiveAt: st.ModTime(), SourcePath: path, Fingerprint: fp,
	}, true
}

// BenchmarkScanFilesCold is the first-run path: every file parsed.
func BenchmarkScanFilesCold(b *testing.B) {
	files := benchCorpus(b, 128)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		if got, _ := ScanFiles(ctx, files, nil, benchParse); len(got) != len(files) {
			b.Fatalf("got %d sessions", len(got))
		}
	}
}

// BenchmarkScanFilesWarm is every subsequent run: nothing changed, so the
// fingerprint check should short-circuit all of the parsing. The gap between
// this and Cold is the whole point of ListOpts.Known.
func BenchmarkScanFilesWarm(b *testing.B) {
	files := benchCorpus(b, 128)
	ctx := context.Background()
	known := map[string]Session{}
	cold, _ := ScanFiles(ctx, files, nil, benchParse)
	for _, s := range cold {
		known[s.SourcePath] = s
	}
	b.ResetTimer()
	for b.Loop() {
		if got, _ := ScanFiles(ctx, files, known, benchParse); len(got) != len(files) {
			b.Fatalf("got %d sessions", len(got))
		}
	}
}

// BenchmarkScanFilesOneChanged is the realistic steady state: you used one
// CLI, so exactly one transcript moved.
func BenchmarkScanFilesOneChanged(b *testing.B) {
	files := benchCorpus(b, 128)
	ctx := context.Background()
	known := map[string]Session{}
	cold, _ := ScanFiles(ctx, files, nil, benchParse)
	for _, s := range cold {
		known[s.SourcePath] = s
	}
	stale := known[files[0]]
	stale.Fingerprint = "stale"
	known[files[0]] = stale
	b.ResetTimer()
	for b.Loop() {
		_, _ = ScanFiles(ctx, files, known, benchParse)
	}
}

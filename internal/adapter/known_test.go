// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKnownFiltersByCLI(t *testing.T) {
	known := map[string]Session{
		"/h/a.jsonl": {CLI: "claude", SourcePath: "/h/a.jsonl"},
		"/h/b.jsonl": {CLI: "codex", SourcePath: "/h/b.jsonl"},
	}
	if got := KnownUnder(known, "claude", "/h"); len(got) != 1 || got[0].CLI != "claude" {
		t.Fatalf("KnownUnder = %+v", got)
	}
	if got := KnownOutside(known, "codex", []string{"/x"}); len(got) != 1 || got[0].CLI != "codex" {
		t.Fatalf("KnownOutside = %+v", got)
	}
}

func TestGlobInTreatsBracketsInDirLiterally(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home[1]")
	f := filepath.Join(dir, "a", "x.json")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := GlobIn(dir, "*", "*.json")
	if err != nil || len(got) != 1 || got[0] != f {
		t.Fatalf("got %v, %v", got, err)
	}
}

// A backslash is a glob escape on Unix: "a\b" as a pattern is "ab".
func TestGlobInTreatsBackslashInDirLiterally(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, `a\b`, "x.json")
	for _, f := range []string{want, filepath.Join(root, "ab", "y.json")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := GlobIn(filepath.Join(root, `a\b`), "*.json")
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("got %v, %v", got, err)
	}
}

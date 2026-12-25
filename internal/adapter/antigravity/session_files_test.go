// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// Trash must take everything keyed by the conversation id: brain/<id>/ and annotations/<id>.pbtxt too.
func TestSessionFilesIncludeBrainAndAnnotations(t *testing.T) {
	home := t.TempDir()
	id := "028cd3f9-cae1-46e3-abe2-c9f2c6a4acf1"
	db := filepath.Join(home, "conversations", id+".db")
	brain := filepath.Join(home, "brain", id, ".system_generated", "tasks", "task-1.log")
	notes := filepath.Join(home, "annotations", id+".pbtxt")
	for _, p := range []string{db, brain, notes} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := (&Adapter{Home: home}).SessionFiles(adapter.Session{CLI: "antigravity", ID: id, SourcePath: db})
	for _, want := range []string{brain, notes} {
		if !slices.Contains(got, want) {
			t.Errorf("SessionFiles = %v; missing %s", got, want)
		}
	}
}

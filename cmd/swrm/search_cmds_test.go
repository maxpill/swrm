// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/config"
)

func writeClaudeTranscript(t *testing.T, path, prompt string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","uuid":"u1","cwd":"/tmp/demo","timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"` + prompt + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureIndexRewritesTheSessionCacheOnlyWhenSessionsChange(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	writeClaudeTranscript(t, filepath.Join(home, "projects", "demo", "a.jsonl"), "inspect the first session")
	previous := slices.Clone(adapter.All())
	adapter.Reset([]adapter.Adapter{&claude.Adapter{Home: home}})
	t.Cleanup(func() { adapter.Reset(previous) })

	if _, err := ensureIndex(false); err != nil {
		t.Fatal(err)
	}
	path := config.SessionCachePath()
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}

	if _, err := ensureIndex(false); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || !st.ModTime().Equal(past) {
		t.Fatalf("an unchanged session list was saved again (err %v)", err)
	}

	writeClaudeTranscript(t, filepath.Join(home, "projects", "demo", "b.jsonl"), "inspect the second session")
	if _, err := ensureIndex(false); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.ModTime().Equal(past) {
		t.Fatalf("a new session was not saved (err %v)", err)
	}
}

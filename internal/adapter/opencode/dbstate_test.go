// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A database whose fingerprint has not moved is not opened, so no count query runs.
func TestUnchangedDatabaseIsNotOpened(t *testing.T) {
	a := databaseFixture(t)
	ctx := context.Background()
	legacy := filepath.Join(a.DataDir, "storage", "session", "global")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	child := `{"id":"ses_db_child","directory":"/w","title":"A child the database hides","time":{"created":1769699613784,"updated":1769699616011}}`
	if err := os.WriteFile(filepath.Join(legacy, "ses_db_child.json"), []byte(child), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(a.DataDir, "opencode.db")
	list := func(known map[string]adapter.Session, prior map[string]adapter.SourceState) ([]adapter.Session, map[string]adapter.SourceState, error) {
		src := adapter.NewSources(prior)
		got, err := a.ListSessions(ctx, adapter.ListOpts{Known: known, Sources: src})
		return got, src.States(), err
	}
	first, states, err := list(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if states[dbPath].FP == "" || len(first) != 3 {
		t.Fatalf("first scan: %d sessions, states %v", len(first), states)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		s.Title = "SENTINEL"
		known[s.SourcePath] = s
	}

	if err := os.Chmod(dbPath, 0); err != nil {
		t.Fatal(err)
	}
	got, next, err := list(known, states)
	if err != nil {
		t.Fatalf("an unchanged database was opened: %v", err)
	}
	if len(got) != len(first) || next[dbPath].FP != states[dbPath].FP {
		t.Errorf("got %d sessions (want %d, the child hidden), state %v", len(got), len(first), next[dbPath])
	}
	for _, s := range got {
		if s.Title != "SENTINEL" {
			t.Errorf("%s: title %q, want the known entry", s.ID, s.Title)
		}
	}

	if err := os.Chmod(dbPath, 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into message values ('msg_db_9', 'ses_db_1', 1769699690000, 1769699690000, '{"role":"user"}')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	got, _, err = list(known, next)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range got {
		if s.ID == "ses_db_1" && s.Title != "Fix the parser" {
			t.Errorf("changed database not read again: title %q", s.Title)
		}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	_ "modernc.org/sqlite"
)

func databaseFixture(t *testing.T) *Adapter {
	t.Helper()
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	statements := []string{
		`create table session (id text primary key, directory text, title text, time_created integer, time_updated integer, parent_id text, time_archived integer)`,
		`create table message (id text primary key, session_id text, time_created integer, time_updated integer, data text)`,
		`create table part (id text primary key, message_id text, session_id text, time_created integer, time_updated integer, data text)`,
		`insert into session values ('ses_db_1', '/work/one', 'Fix the parser', 1769699610000, 1769699620000, null, null)`,
		`insert into session values ('ses_db_2', '/work/two', 'New session - 2026-08-12T10:00:00.000Z', 1769699630000, 1769699640000, null, null)`,
		`insert into session values ('ses_db_child', '/work/two', 'Child session - 2026-08-12T10:00:00.000Z', 1769699630000, 1769699650000, 'ses_db_2', null)`,
		`insert into session values ('ses_db_old', '/work/two', 'Archived', 1769699630000, 1769699660000, null, 1769699670000)`,
		`insert into session values ('ses_db_empty', '/work/two', 'New session - 2026-04-06T16:11:40.947Z', 1769699630000, 1769699630100, null, null)`,
		`insert into message values ('msg_db_empty', 'ses_db_empty', 1769699630050, 1769699630050, '{"role":"user"}')`,
		`insert into part values ('part_db_5', 'msg_db_empty', 'ses_db_empty', 1769699630051, 1769699630051, '{"type":"text","text":""}')`,
		`insert into session values ('ses_db_tag', '/work/tag', '[ACME]   General acme agent', 1769699630000, 1769699630500, null, null)`,
		`insert into message values ('msg_db_4', 'ses_db_tag', 1769699631000, 1769699631000, '{"role":"user"}')`,
		`insert into part values ('part_db_4', 'msg_db_4', 'ses_db_tag', 1769699631001, 1769699631001, '{"type":"text","text":"something else entirely"}')`,
		`insert into message values ('msg_db_1', 'ses_db_1', 1769699611000, 1769699611000, '{"role":"user","time":{"created":1769699611000}}')`,
		`insert into message values ('msg_db_2', 'ses_db_1', 1769699612000, 1769699612000, '{"role":"assistant","time":{"created":1769699612000},"modelID":"gpt-5"}')`,
		`insert into message values ('msg_db_3', 'ses_db_2', 1769699631000, 1769699631000, '{"role":"user","time":{"created":1769699631000}}')`,
		`insert into part values ('part_db_1', 'msg_db_1', 'ses_db_1', 1769699611001, 1769699611001, '{"type":"text","text":"repair the import queue"}')`,
		`insert into part values ('part_db_2', 'msg_db_2', 'ses_db_1', 1769699612001, 1769699612001, '{"type":"text","text":"I will update the parser."}')`,
		`insert into part values ('part_db_3', 'msg_db_3', 'ses_db_2', 1769699631001, 1769699631001, '{"type":"text","text":"rebuild the import queue"}')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return &Adapter{DataDir: root}
}

func TestListSessionsReadsSQLite(t *testing.T) {
	a := databaseFixture(t)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("got %d sessions, want 3 (child, archived and empty skipped): %#v", len(sessions), sessions)
	}
	byID := make(map[string]adapter.Session, len(sessions))
	for _, s := range sessions {
		byID[s.ID] = s
	}
	first := byID["ses_db_1"]
	if first.Title != "Fix the parser" || first.MessageCount != 2 || first.Model != "gpt-5" {
		t.Errorf("db session = %#v, want title/count/model from SQLite", first)
	}
	second := byID["ses_db_2"]
	if second.Title != "rebuild the import queue" {
		t.Errorf("generic DB title = %q, want the first user prompt", second.Title)
	}
	if tag := byID["ses_db_tag"]; tag.Title != "[ACME] General acme agent" {
		t.Errorf("explicit title = %q, want it kept", tag.Title)
	}
	if first.SourcePath != filepath.Join(a.DataDir, "opencode.db")+"#ses_db_1" || first.Fingerprint == "" {
		t.Errorf("DB source metadata = %q/%q", first.SourcePath, first.Fingerprint)
	}
	if !isDatabaseSession(first) || databaseRoot(first) != a.DataDir {
		t.Errorf("session %q not recognised as a database session", first.SourcePath)
	}
}

func TestSQLiteMessagesPreviewAndTranscript(t *testing.T) {
	a := databaseFixture(t)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var s adapter.Session
	for _, candidate := range sessions {
		if candidate.ID == "ses_db_1" {
			s = candidate
		}
	}
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Anchor != "msg_db_1" || msgs[1].Speaker != "gpt-5" {
		t.Fatalf("messages = %#v", msgs)
	}
	preview, err := a.Preview(context.Background(), s, 4)
	if err != nil || !strings.Contains(preview, "I will update the parser") {
		t.Errorf("preview = %q, err %v", preview, err)
	}
	transcript, err := a.Transcript(context.Background(), s)
	if err != nil || !strings.Contains(transcript, "repair the import queue") {
		t.Errorf("transcript = %q, err %v", transcript, err)
	}
}

func TestDatabaseScanIsPerSession(t *testing.T) {
	a := databaseFixture(t)
	ctx := context.Background()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]adapter.Session{}
	for _, s := range sessions {
		if _, dup := known[s.SourcePath]; dup {
			t.Fatalf("SourcePath %q shared by two sessions", s.SourcePath)
		}
		s.Title = "SENTINEL"
		known[s.SourcePath] = s
	}

	db, err := sql.Open("sqlite", filepath.Join(a.DataDir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`insert into message values ('msg_db_5', 'ses_db_1', 1769699690000, 1769699690000, '{"role":"user"}')`); err != nil {
		t.Fatal(err)
	}

	got, err := a.ListSessions(ctx, adapter.ListOpts{Known: known})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range got {
		switch s.ID {
		case "ses_db_1":
			if s.Title != "Fix the parser" || s.MessageCount != 2 {
				t.Errorf("changed session = %q/%d, want a rescan", s.Title, s.MessageCount)
			}
		default:
			if s.Title != "SENTINEL" {
				t.Errorf("unchanged session %s re-read (title %q)", s.ID, s.Title)
			}
		}
	}
}

func TestDatabaseFailureKeepsKnownSessions(t *testing.T) {
	a := databaseFixture(t)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]adapter.Session{}
	for _, s := range sessions {
		known[s.SourcePath] = s
	}
	if err := os.WriteFile(filepath.Join(a.DataDir, "opencode.db"), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) || len(got) != len(sessions) {
		t.Fatalf("got %d sessions, err %v; want the cached %d with a partial error", len(got), err, len(sessions))
	}
}

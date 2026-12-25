// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

func TestListSessionsHonoursCancelledContext(t *testing.T) {
	a := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := a.ListSessions(ctx, adapter.ListOpts{})
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("got %d sessions, err %v; want nil, context.Canceled", len(got), err)
	}
}

func TestFailedReadKeepsKnownEntryAndOldFingerprint(t *testing.T) {
	a := newFixture(t)
	first := list(t, a, adapter.ListOpts{})
	good := first[realID]

	path := good.SourcePath
	if err := os.WriteFile(path, []byte("this is not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	known := map[string]adapter.Session{path: good}
	got := list(t, a, adapter.ListOpts{Known: known})[realID]
	if got.Title != good.Title || got.Fingerprint != good.Fingerprint {
		t.Errorf("unreadable rewrite replaced the known entry: %+v", got)
	}

	// With nothing known the file still lists, but under no fingerprint, so
	// the next scan reads it again instead of trusting the failure.
	if err := os.WriteFile(filepath.Join(a.Home, "conversations", freshID+".db"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	fresh := list(t, a, adapter.ListOpts{})[freshID]
	if fresh.Title != "(untitled)" || fresh.Fingerprint != "" {
		t.Errorf("unreadable fresh entry = %+v", fresh)
	}
}

func TestWALChangeInvalidatesFingerprint(t *testing.T) {
	a := newFixture(t)
	before := list(t, a, adapter.ListOpts{})[realID]
	if got := adapter.FileFingerprint(mustStat(t, before.SourcePath)); got != before.Fingerprint {
		t.Errorf("fingerprint without a -wal file = %q, want the plain file fingerprint %q", before.Fingerprint, got)
	}
	if err := os.WriteFile(before.SourcePath+"-wal", []byte("committed but not checkpointed"), 0o644); err != nil {
		t.Fatal(err)
	}
	after := list(t, a, adapter.ListOpts{})[realID]
	if before.Fingerprint == after.Fingerprint {
		t.Fatal("a -wal file did not change the fingerprint")
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestReadableConversationWithoutPromptIsDropped(t *testing.T) {
	a := newFixture(t)
	path := filepath.Join(a.Home, "conversations", childID+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`create table steps (idx integer primary key,
		step_type integer not null default 0, step_payload blob)`); err != nil {
		t.Fatal(err)
	}
	if _, ok := list(t, a, adapter.ListOpts{})[childID]; ok {
		t.Error("a readable conversation with no title and no prompt was listed")
	}
}

func TestProfileSessionsRecordTheirAccount(t *testing.T) {
	a := newFixture(t)
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "antigravity", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	writeConvDB(t, filepath.Join(p.Home, ".gemini", "antigravity-cli"), childID, "Work conversation")

	got := list(t, a, adapter.ListOpts{})
	if got[childID].Account != "work" {
		t.Errorf("profile session Account = %q, want work", got[childID].Account)
	}
	if got[realID].Account != "" {
		t.Errorf("default-home session Account = %q, want empty", got[realID].Account)
	}
}

func TestUnreadableHomeKeepsItsKnownSessions(t *testing.T) {
	a := newFixture(t)
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "antigravity", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(p.Home, ".gemini", "antigravity-cli")
	writeConvDB(t, cli, childID, "Work conversation")
	first := list(t, a, adapter.ListOpts{})
	known := map[string]adapter.Session{first[childID].SourcePath: first[childID]}

	// conversations/ becomes a plain file: ReadDir fails with something other
	// than "does not exist".
	if err := os.RemoveAll(filepath.Join(cli, "conversations")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cli, "conversations"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("err = %v, want a PartialError", err)
	}
	found := false
	for _, s := range sessions {
		found = found || s.ID == childID
	}
	if !found {
		t.Error("an unreadable home erased its known sessions")
	}
}

// Inside a profile session HOME is the profile home, so the adapter's own
// home is the profile's; its sessions still belong to the profile.
func TestProfileHomeThatIsTheAdapterHomeStillRecordsTheAccount(t *testing.T) {
	a := newFixture(t)
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "antigravity", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	a.Home = filepath.Join(p.Home, ".gemini", "antigravity-cli")
	writeConvDB(t, a.Home, childID, "Work conversation")
	if got := list(t, a, adapter.ListOpts{})[childID]; got.Account != "work" {
		t.Errorf("Account = %q, want work", got.Account)
	}
}

// A cancelled scan returns an error rather than a list of unread conversations.
func TestListSessionsReportsCancellation(t *testing.T) {
	a := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := a.ListSessions(ctx, adapter.ListOpts{}); err == nil {
		t.Fatalf("cancelled scan returned %d sessions and no error", len(got))
	}
}

func TestListSessionsDropsEmptyConversations(t *testing.T) {
	a := newFixture(t)
	const emptyID = "eeeeeeee-0000-0000-0000-000000000000"
	db, err := sql.Open("sqlite", filepath.Join(a.Home, "conversations", emptyID+".db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`create table steps (idx integer primary key, step_type integer not null default 0, step_payload blob)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.ID == emptyID {
			t.Fatalf("empty conversation listed as %q", s.Title)
		}
	}
}

// An unreadable conversations dir keeps its cached sessions in the merge.
func TestListSessionsKeepsKnownWhenHomeUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	a := newFixture(t)
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) == 0 {
		t.Fatalf("first scan = %d, %v", len(first), err)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		known[s.SourcePath] = s
	}
	dir := filepath.Join(a.Home, "conversations")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("err = %v, want a PartialError", err)
	}
	if len(got) != len(first) {
		t.Fatalf("kept %d of %d known sessions", len(got), len(first))
	}
}

// The summaries index must load when the raw_summary column is absent.
func TestSummariesWithoutRawSummaryColumn(t *testing.T) {
	a := newFixture(t)
	writeConvDB(t, a.Home, childID, "a subagent task")
	db, err := sql.Open("sqlite", filepath.Join(a.Home, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`create table conversation_summaries (conversation_id text,
		title text not null default "", preview text not null default "",
		last_modified_time datetime not null, last_user_input_time datetime not null,
		workspace_uris text not null, parent_conversation_id text not null default "")`); err != nil {
		t.Fatal(err)
	}
	for _, r := range [][]any{
		{realID, "Old Agy Title", "", "2026-09-25 14:17:20+00:00", "2026-09-25 14:08:43+00:00", `[]`, ""},
		{childID, "child", "", "2026-09-26 10:00:00+00:00", "2026-09-26 10:00:00+00:00", `[]`, realID},
	} {
		if _, err := db.Exec("insert into conversation_summaries values (?, ?, ?, ?, ?, ?, ?)", r...); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	got := list(t, a, adapter.ListOpts{})
	if _, ok := got[childID]; ok {
		t.Error("sub-agent listed")
	}
	if got[realID].Title != "Old Agy Title" {
		t.Errorf("title = %q, want the stored one", got[realID].Title)
	}
}

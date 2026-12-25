// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// Steps agy has not checkpointed live only in the -wal; an immutable read of
// the main file saw the conversation as it was before them.
func TestOpenConversationReadsStepsStillInTheWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conv.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		"pragma journal_mode=wal",
		"pragma wal_autocheckpoint=0",
		"create table steps (idx integer primary key, step_type integer, step_payload blob)",
		"pragma wal_checkpoint(truncate)",
		"insert into steps (step_type, step_payload) values (14, x'00'), (15, x'00')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	conv, err := openConversation(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conv.Close() }()
	var n int
	if err := conv.QueryRow("select count(*) from steps").Scan(&n); err != nil || n != 2 {
		t.Fatalf("steps = %d, %v; want the 2 in the WAL", n, err)
	}
}

func TestSummariesSurviveNullColumns(t *testing.T) {
	a := newFixture(t)
	writeConvDB(t, a.Home, childID, "a subagent task")
	db, err := sql.Open("sqlite", filepath.Join(a.Home, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`create table conversation_summaries (conversation_id text, title text,
		preview text, last_modified_time datetime, last_user_input_time datetime,
		workspace_uris text, parent_conversation_id text, raw_summary blob)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("insert into conversation_summaries values (?, null, null, null, null, null, ?, null)", childID, realID); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	if _, ok := list(t, a, adapter.ListOpts{})[childID]; ok {
		t.Error("a sub-agent whose summary row has NULL columns was listed")
	}
}

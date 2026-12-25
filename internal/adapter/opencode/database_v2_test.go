// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// The 2.x tables as 2.5.1 creates them (trimmed to the columns swrm reads),
// with rows shaped like a real 2.5.1 database: ses_db_1 opened in 2.x (copied
// into session_v2, continued there), ses_v2_only created by 2.x.
func addV2Tables(t *testing.T, a *Adapter) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.DataDir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, statement := range []string{
		`create table session_v2 (id text primary key, project_id text not null, parent_id text, directory text not null, title text, version text not null, model text, time_created integer not null, time_updated integer not null, time_archived integer)`,
		`create table session_message (id text primary key, session_id text not null, type text not null, seq integer not null, time_created integer not null, time_updated integer not null, data text not null)`,
		`insert into session_v2 values ('ses_db_1', 'p1', null, '/work/one', 'Fix the parser', '1.19.6', '{"id":"MiniMax-M4","providerID":"minimax"}', 1769699610000, 1769699700000, null)`,
		`insert into session_message values ('msg_db_1', 'ses_db_1', 'user', 0, 1769699611000, 1769699611000, '{"text":"repair the import queue","time":{"created":1769699611000}}')`,
		`insert into session_message values ('msg_db_2', 'ses_db_1', 'assistant', 1, 1769699612000, 1769699612000, '{"model":{"id":"gpt-5","providerID":"openai"},"content":[{"type":"text","text":"I will update the parser."}]}')`,
		`insert into session_message values ('msg_v2_3', 'ses_db_1', 'user', 2, 1769699690000, 1769699690000, '{"text":"now run the tests"}')`,
		`insert into session_message values ('msg_v2_4', 'ses_db_1', 'assistant', 3, 1769699691000, 1769699691000, '{"model":{"id":"MiniMax-M4","providerID":"minimax"},"content":[{"type":"reasoning","text":"hm"},{"type":"text","text":"Tests pass."},{"type":"text","text":"All 12."}]}')`,
		`insert into session_message values ('msg_v2_5', 'ses_db_1', 'assistant', 4, 1769699692000, 1769699692000, '{"content":[]}')`,
		`insert into session_v2 values ('ses_v2_only', 'p2', null, '/work/three', null, '2.5.1', null, 1769699800000, 1769699810000, null)`,
		`insert into session_message values ('msg_v2_6', 'ses_v2_only', 'user', 1, 1769699801000, 1769699801000, '{"text":"Reply with exactly: OK"}')`,
		`insert into session_message values ('msg_v2_7', 'ses_v2_only', 'assistant', 2, 1769699802000, 1769699802000, '{"model":{"id":"claude-opus-5-5"},"content":[{"type":"text","text":"OK"}]}')`,
		`insert into session_v2 values ('ses_v2_child', 'p2', 'ses_v2_only', '/work/three', 'sub', '2.5.1', null, 1769699800000, 1769699810000, null)`,
		`insert into session_v2 values ('ses_db_tag', 'p3', null, '/work/tag', 'tag', '2.5.1', null, 1769699630000, 1769699640000, 1769699650000)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
}

func TestListSessionsReadsOpenCode2Tables(t *testing.T) {
	a := databaseFixture(t)
	addV2Tables(t, a)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]adapter.Session{}
	for _, s := range sessions {
		if _, dup := byID[s.ID]; dup {
			t.Errorf("%s listed twice", s.ID)
		}
		byID[s.ID] = s
	}
	if _, ok := byID["ses_db_tag"]; ok {
		t.Error("a session archived in 2.x came back from its 1.x row")
	}
	if _, ok := byID["ses_v2_child"]; ok {
		t.Error("a 2.x child session was listed")
	}
	migrated := byID["ses_db_1"]
	if migrated.MessageCount != 4 || migrated.Model != "MiniMax-M4" {
		t.Errorf("migrated session = %+v, want the 2.x rows (4 turns, last model)", migrated)
	}
	only, ok := byID["ses_v2_only"]
	if !ok || only.Title != "Reply with exactly: OK" || only.Model != "claude-opus-5-5" || only.Cwd != "/work/three" {
		t.Fatalf("2.x-only session = %+v", only)
	}
	for _, s := range []adapter.Session{migrated, only} {
		msgs, err := a.Messages(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != s.MessageCount {
			t.Errorf("%s: MessageCount %d, Messages %d", s.ID, s.MessageCount, len(msgs))
		}
	}
	msgs, _ := a.Messages(context.Background(), migrated)
	if last := msgs[len(msgs)-1]; last.Text != "Tests pass.\n\nAll 12." || last.Anchor != "msg_v2_4" || last.Speaker != adapter.ShortModel("MiniMax-M4") {
		t.Errorf("last turn = %+v", last)
	}
}

// execFixture runs a testdata SQL file, one statement per line.
func execFixture(t *testing.T, a *Adapter, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(a.DataDir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, statement := range strings.Split(strings.TrimSpace(string(data)), ";\n") {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// 2.x keeps tool calls as content items, and 2.5.1 writes a new assistant
// message's items as session_part rows, leaving its content empty.
func TestOpenCode2ToolsAndPartRows(t *testing.T) {
	a := databaseFixture(t)
	addV2Tables(t, a)
	execFixture(t, a, "v2_tools.sql")
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]adapter.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	turns := func(id string) []adapter.Message {
		t.Helper()
		s, ok := byID[id]
		if !ok {
			t.Fatalf("%s not listed", id)
		}
		msgs, err := a.Messages(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != s.MessageCount {
			t.Errorf("%s: MessageCount %d, Messages %d: %#v", id, s.MessageCount, len(msgs), msgs)
		}
		return msgs
	}

	migrated := turns("ses_v2_tools")
	if len(migrated) != 2 || migrated[1].Text != "It printed TOOL_OK." {
		t.Fatalf("migrated turns = %#v", migrated)
	}
	if tools := migrated[1].Tools; len(tools) != 2 ||
		tools[0].Name != "bash" || tools[0].Summary != "echo TOOL_OK" || tools[0].Output != "TOOL_OK" ||
		tools[1].Name != "webfetch" || tools[1].Output != "Request failed with status code: 403" || tools[0].Failed || !tools[1].Failed {
		t.Errorf("migrated tools = %#v", tools)
	}

	parts := turns("ses_v2_parts")
	if len(parts) != 3 || parts[0].Text != "list the go files and fix them" || parts[1].Text != "Two files; both are fixed." ||
		parts[2].Text != "Parts come first.\n\nInline comes after." {
		t.Fatalf("part-row turns = %#v", parts)
	}
	tools := parts[1].Tools
	if len(tools) != 3 || tools[0].Name != "shell" || tools[0].Summary != "ls *.go" || tools[0].Output != "a.go\nb.go" {
		t.Fatalf("part-row tools = %#v", tools)
	}
	if !slices.Equal(tools[1].Files, []string{"/work/five/a.go"}) || !slices.Equal(tools[2].Files, []string{"/work/five/b.go"}) {
		t.Errorf("edit/patch files = %#v / %#v", tools[1], tools[2])
	}
}

// OpenCode 2 migrates every 1.x session once, then records it in kv; a 2.x
// delete removes only the session_v2 row, so the 1.x row must not come back.
func TestCompletedMigrationListsOnlyOpenCode2Sessions(t *testing.T) {
	a := databaseFixture(t)
	addV2Tables(t, a)
	execFixture(t, a, "v2_migrated.sql")
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	if want := []string{"ses_db_1", "ses_v2_only"}; !slices.Equal(ids, want) {
		t.Errorf("listed %v, want %v: a session deleted in 2.x came back from its 1.x row", ids, want)
	}
}

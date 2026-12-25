// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"

	_ "modernc.org/sqlite"
)

// stateThread is one row of Codex's state_5.sqlite threads table, reduced to
// the columns swrm reads.
type stateThread struct {
	id, rolloutPath, source, threadSource, cwd, title, name, branch, model string
	createdMs, updatedMs                                                   int64
	archived                                                               bool
}

func execSQL(t *testing.T, path string, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return db
}

func writeStateDB(t *testing.T, home string, rows ...stateThread) {
	t.Helper()
	db := execSQL(t, filepath.Join(home, "state_5.sqlite"), `create table threads (
		id text primary key, rollout_path text not null, created_at integer not null, updated_at integer not null,
		source text not null, model_provider text not null default 'openai', cwd text not null, title text not null,
		archived integer not null default 0, git_branch text, first_user_message text not null default '',
		model text, created_at_ms integer, updated_at_ms integer, thread_source text,
		history_mode text not null default 'paginated', name text, attached_thread_parent_id text)`)
	for _, r := range rows {
		if r.source == "" {
			r.source = "cli"
		}
		if _, err := db.Exec(`insert into threads (id, rollout_path, created_at, updated_at, source, cwd, title, archived,
			git_branch, model, created_at_ms, updated_at_ms, thread_source, name) values (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.id, r.rolloutPath, r.createdMs/1000, r.updatedMs/1000, r.source, r.cwd, r.title, r.archived,
			nullable(r.branch), nullable(r.model), r.createdMs, r.updatedMs, nullable(r.threadSource), nullable(r.name)); err != nil {
			t.Fatal(err)
		}
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Codex keeps its databases in WAL mode; rows it has not checkpointed live
// only in the -wal, which an immutable connection would not see.
func TestOpenDBReadsUncheckpointedWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state_5.sqlite")
	execSQL(t, path, "pragma journal_mode=wal", "pragma wal_autocheckpoint=0",
		"create table threads (id text, name text)", "pragma wal_checkpoint(truncate)",
		"insert into threads values ('a', 'in the wal')")
	if st, err := os.Stat(path + "-wal"); err != nil || st.Size() == 0 {
		t.Fatalf("fixture has no WAL content: %v", err)
	}
	db, err := openDB(path, "select id from threads limit 0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var name string
	if err := db.QueryRow("select name from threads where id = 'a'").Scan(&name); err != nil || name != "in the wal" {
		t.Errorf("name = %q, err %v", name, err)
	}
}

const (
	threadA = "01a0f000-0000-7000-8000-00000000000a" // a conversation whose rollout is gone
	threadB = "01a0f000-0000-7000-8000-00000000000b" // a Codex Desktop import whose rollout is gone
	threadN = "01a0f000-0000-7000-8000-00000000000c" // nothing typed but a slash command
)

// writeHistoryDB builds thread_history_1.sqlite from the sanitized item
// fixtures, each thread at items revision rev.
func writeHistoryDB(t *testing.T, home, rev string) {
	t.Helper()
	db := execSQL(t, filepath.Join(home, "thread_history_1.sqlite"),
		`create table thread_items (thread_id text not null, turn_id text not null, item_id text not null,
			rollout_ordinal integer not null, created_at_ms integer not null, item_json text not null,
			item_type text not null default '', updated_at_ordinal integer not null default 0,
			started_at_ms integer, completed_at_ms integer, primary key (thread_id, turn_id, item_id))`,
		`create table thread_history_projection_state (thread_id text primary key,
			next_rollout_byte_offset integer not null, next_rollout_ordinal integer not null,
			items_revision text, items_revision_byte_offset integer)`)
	raw, err := os.ReadFile(filepath.Join("testdata", "thread_history", "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	threads := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row struct {
			Thread, Turn string
			Ordinal      int
			CreatedAtMs  int64 `json:"created_at_ms"`
			Item         json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		var it struct{ Type, ID string }
		_ = json.Unmarshal(row.Item, &it)
		if _, err := db.Exec(`insert into thread_items (thread_id, turn_id, item_id, rollout_ordinal, created_at_ms, item_json, item_type)
			values (?,?,?,?,?,?,?)`, row.Thread, row.Turn, it.ID, row.Ordinal, row.CreatedAtMs, string(row.Item), it.Type); err != nil {
			t.Fatal(err)
		}
		threads[row.Thread] = max(threads[row.Thread], row.Ordinal+1)
	}
	for id, next := range threads {
		if _, err := db.Exec(`insert into thread_history_projection_state values (?, 0, ?, ?, 0)`, id, next, rev); err != nil {
			t.Fatal(err)
		}
	}
}

// historyHome is a Codex home holding one rollout and the thread history of
// conversations whose rollouts are gone or compressed.
func historyHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	rollout := writeRollout(t, home, "rollout-2026-12-15T10-00-00-"+newID+".jsonl", currentRollout(newID)...)
	day := filepath.Join(home, "sessions", "2026", "11", "20")
	zst := filepath.Join(day, "rollout-2026-11-20T21-22-31-"+threadB+".jsonl")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zst+".zst", []byte("not read"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(home, "sessions", "2026", "08", "11", "rollout-2026-08-11T18-53-48-"+threadA+".jsonl")
	writeStateDB(t, home,
		stateThread{id: newID, rolloutPath: rollout, cwd: "/w", createdMs: 1797000000000, updatedMs: 1797000000000},
		stateThread{id: threadA, rolloutPath: gone, source: "vscode", cwd: "/work/proj", branch: "main", model: "gpt-6",
			name: "Fetcher retry", createdMs: 1797000000000, updatedMs: 1797000060000},
		stateThread{id: threadB, rolloutPath: zst, source: "vscode", cwd: "/work", name: "Imported session",
			createdMs: 1796000000000, updatedMs: 1796000300000},
		stateThread{id: threadN, rolloutPath: gone + "-n", cwd: "/work", createdMs: 1797000000000, updatedMs: 1797000000000},
		stateThread{id: "01a0f000-0000-7000-8000-0000000000d1", rolloutPath: gone + "-d1", source: `{"subagent":{"other":"guardian"}}`,
			threadSource: "guardian_review", cwd: "/work", createdMs: 1797000000000, updatedMs: 1797000000000},
		stateThread{id: "01a0f000-0000-7000-8000-0000000000d2", rolloutPath: gone + "-d2", archived: true, cwd: "/work",
			createdMs: 1797000000000, updatedMs: 1797000000000})
	writeHistoryDB(t, home, "REV1")
	return home
}

func TestThreadHistoryListsConversationsWhoseRolloutIsGone(t *testing.T) {
	home := historyHome(t)
	a := &Adapter{Home: home}
	got := listByID(t, home)
	if len(got) != 3 {
		t.Fatalf("listed %d sessions, want the rollout plus threads A and B: %v", len(got), got)
	}
	s, ok := got[threadA]
	if !ok {
		t.Fatal("thread whose rollout is gone not listed")
	}
	db := filepath.Join(home, "thread_history_1.sqlite")
	if s.SourcePath != db+"#"+threadA || s.Cwd != "/work/proj" || s.Branch != "main" || s.Model != "gpt-6" ||
		s.Title != "Fetcher retry" || s.CreatedAt.UnixMilli() != 1797000000000 || s.LastActiveAt.UnixMilli() != 1797000060000 {
		t.Errorf("session = %+v", s)
	}
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ speaker, text, anchor string }{
		{"You", "Read PLAN.md and add a retry to the fetcher", "ordinal:2"},
		{"Codex", "Reading the plan first.", "ordinal:4"},
		{"Codex", "Added the retry. May I delete the old rows?", "ordinal:9"},
		{"You", "Yes, keep the old rows", "ordinal:11"},
		{"Codex", "Kept them.", "ordinal:12"},
	}
	if len(msgs) != len(want) || s.MessageCount != len(msgs) {
		t.Fatalf("MessageCount %d, messages %+v", s.MessageCount, msgs)
	}
	for i, w := range want {
		if m := msgs[i]; m.Speaker != w.speaker || m.Text != w.text || m.Anchor != w.anchor || m.At.IsZero() {
			t.Errorf("message %d = %s %q @%s, want %s %q @%s", i, m.Speaker, m.Text, m.Anchor, w.speaker, w.text, w.anchor)
		}
	}
	tools := msgs[1].Tools
	if len(tools) != 4 {
		t.Fatalf("tools = %#v", tools)
	}
	if tools[0].Name != "exec_command" || tools[0].Summary != "cat PLAN.md | head -20" || tools[0].Output != "# Plan\n1. add retry" {
		t.Errorf("command = %#v", tools[0])
	}
	if len(tools[1].Files) != 1 || tools[1].Files[0] != "/work/proj/fetch.go" {
		t.Errorf("file change = %#v", tools[1])
	}
	if tools[2].Name != "github.search_branches" || tools[2].Summary != "main" || tools[2].Output != "Action completed." {
		t.Errorf("mcp = %#v", tools[2])
	}
	if tools[3].Name != "web_search" || tools[3].Summary != "go retry backoff" {
		t.Errorf("web search = %#v", tools[3])
	}
	tr, err := a.Transcript(context.Background(), s)
	if err != nil || !strings.HasPrefix(tr, "Read PLAN.md and add a retry to the fetcher\nReading the plan first.\n") || strings.Contains(tr, "Plan\n1.") {
		t.Errorf("transcript = %q, err %v", tr, err)
	}

	imp := got[threadB]
	impMsgs, err := a.Messages(context.Background(), imp)
	if err != nil || len(impMsgs) != 2 || imp.MessageCount != 2 || imp.Title != "give me yesterday's ingest reports" {
		t.Fatalf("import = %+v, messages %+v, err %v", imp, impMsgs, err)
	}
	if tc := impMsgs[1].Tools; len(tc) != 1 || tc[0].Summary != "ls ~/reports" || tc[0].Output != "monday.csv" {
		t.Errorf("import tools = %#v", tc)
	}
}

// Codex resumes, forks and deletes a thread through its rollout; without one
// the conversation is read-only, and handing it off is how it continues.
func TestThreadHistorySessionsAreReadOnly(t *testing.T) {
	home := historyHome(t)
	a := &Adapter{Home: home}
	s := listByID(t, home)[threadA]
	if _, err := a.ResumeCommand(s); err == nil {
		t.Error("ResumeCommand accepted a thread with no rollout")
	}
	if _, err := a.ForkCommand(s); err == nil {
		t.Error("ForkCommand accepted a thread with no rollout")
	}
	if _, err := a.Fork(context.Background(), s, "ordinal:2"); err == nil {
		t.Error("Fork accepted a thread with no rollout")
	}
	if files := a.SessionFiles(s); len(files) != 0 {
		t.Errorf("SessionFiles = %v; the thread history is shared by every thread", files)
	}
}

func TestThreadHistoryHonoursKnown(t *testing.T) {
	home := historyHome(t)
	a := &Adapter{Home: home}
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		s.Model, s.MessageCount = "SENTINEL", -1
		known[s.SourcePath] = s
	}
	cached, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cached {
		if s.Model != "SENTINEL" {
			t.Errorf("%s re-read despite a matching fingerprint", s.ID)
		}
	}
	writeHistoryDBRevision(t, home, threadA, "REV2")
	again, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range again {
		if s.ID == threadA && s.Model == "SENTINEL" {
			t.Error("a new items revision did not re-read the thread")
		}
	}
}

func writeHistoryDBRevision(t *testing.T, home, id, rev string) {
	t.Helper()
	execSQL(t, filepath.Join(home, "thread_history_1.sqlite"),
		"update thread_history_projection_state set items_revision = '"+rev+"' where thread_id = '"+id+"'")
}

// A home whose sessions tree cannot be read carries its known sessions, the
// thread history's included, and lists none of them twice.
func TestThreadHistoryCarriedWhenRolloutsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	home := historyHome(t)
	a := &Adapter{Home: home}
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) != 3 {
		t.Fatalf("first = %d, %v", len(first), err)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		known[s.SourcePath] = s
	}
	day := filepath.Join(home, "sessions", "2026", "09")
	if err := os.Chmod(day, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(day, 0o755) })
	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) || len(got) != 3 {
		t.Fatalf("got %d sessions, err %v; want all three once and a PartialError", len(got), err)
	}
}

func TestShellWords(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		ok   bool
	}{
		{`/bin/zsh -lc 'cat PLAN.md | head -20'`, []string{"/bin/zsh", "-lc", "cat PLAN.md | head -20"}, true},
		{`/bin/zsh -lc 'echo '"'"'hi'"'"''`, []string{"/bin/zsh", "-lc", "echo 'hi'"}, true},
		{`bash -c "printf \"%s\\n\" \$HOME"`, []string{"bash", "-c", `printf "%s\n" $HOME`}, true},
		{`a\ b  c`, []string{"a b", "c"}, true},
		{`''`, []string{""}, true},
		{`echo 'open`, nil, false},
		{`echo "open`, nil, false},
	} {
		got, ok := shellWords(tc.in)
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("shellWords(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// One scan opens the state database once, for rolloutless threads and for names.
func TestScanOpensStateDBOnce(t *testing.T) {
	home := historyHome(t)
	dials := 0
	saved := dialDB
	dialDB = func(path, extra string) (*sql.DB, error) {
		if filepath.Base(path) == stateDB {
			dials++
		}
		return saved(path, extra)
	}
	t.Cleanup(func() { dialDB = saved })
	if got := listByID(t, home); len(got) != 3 || got[threadA].Title != "Fetcher retry" {
		t.Fatalf("listed %v", got)
	}
	if dials != 1 {
		t.Errorf("state_5.sqlite opened %d times in one scan, want 1", dials)
	}
}

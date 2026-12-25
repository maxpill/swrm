// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// OpenCode's migration to SQLite leaves the legacy message files behind;
// the same message must not be billed twice.
func TestScanUsageCountsOpenCodeMessageOnceAcrossLayouts(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	writeFile(t, filepath.Join(home, ".local", "share", "opencode", "storage", "message", "ses_db_1", "msg_3.json"),
		`{"role":"assistant","modelID":"MiniMax-M3","cost":0.05,"time":{"created":1754049700000},`+
			`"tokens":{"input":500,"output":50,"cache":{"read":0,"write":0}}}`)
	got, _ := ScanUsage(context.Background())
	n := 0
	for _, r := range got {
		if r.DedupKey == "opencode/msg_3" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("msg_3 counted %d times, want 1", n)
	}
}

func TestScanUsageOpenCodeChildSessionBillsParentAndReasoning(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	execDB(t, dbPath, `INSERT INTO session (id, parent_id) VALUES ('ses_child', 'ses_db_1');
INSERT INTO message VALUES ('msg_c', 'ses_child', 1754049800000, '{"role":"assistant","modelID":"MiniMax-M3","cost":0,"tokens":{"input":10,"output":5,"reasoning":20,"cache":{"read":0,"write":0}}}');`)
	got, _ := ScanUsage(context.Background())
	for _, r := range got {
		if r.DedupKey != "opencode/msg_c" {
			continue
		}
		if r.Session != "opencode/ses_db_1" {
			t.Errorf("child session spend attributed to %q", r.Session)
		}
		if r.Output != 25 {
			t.Errorf("output = %d, want 25 (reasoning billed as output)", r.Output)
		}
		return
	}
	t.Fatal("child message missing")
}

// New OpenCode rows land in the WAL; the main file's mtime does not move
// until a checkpoint.
func TestScanUsageRescansOpenCodeDBWhenOnlyTheWALChanged(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	first, _ := ScanUsage(context.Background())

	st, _ := os.Stat(dbPath)
	writeFile(t, dbPath+"-wal", "pretend frames")
	cache := loadUsageCache()
	cf := cache.Files[dbPath]
	cf.Records = nil
	cache.Files[dbPath] = cf
	if err := saveUsageCache(cache); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(dbPath, st.ModTime(), st.ModTime())

	second, _ := ScanUsage(context.Background())
	if len(second) != len(first) {
		t.Errorf("WAL change ignored: %d records, want %d", len(second), len(first))
	}
}

func execDB(t *testing.T, path, q string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

// OpenCode 2 writes assistant turns to session_message with the model under
// model.id and no role in the blob; a session it copied from 1.x keeps the
// message ids, so a copied turn is still counted once.
func TestScanUsageReadsOpenCode2SessionMessages(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	execDB(t, dbPath, `CREATE TABLE session_v2 (id text primary key, parent_id text);
CREATE TABLE session_message (id text primary key, session_id text, type text, seq integer, time_created integer, data text);
INSERT INTO session_v2 VALUES ('ses_v2', null), ('ses_v2_child', 'ses_v2');
INSERT INTO session_message VALUES ('msg_v2', 'ses_v2', 'assistant', 1, 1754049900000, '{"model":{"id":"MiniMax-M4","providerID":"minimax"},"cost":0.03,"tokens":{"input":100,"output":5,"reasoning":0,"cache":{"read":0,"write":0}}}');
INSERT INTO session_message VALUES ('msg_v2_kid', 'ses_v2_child', 'assistant', 1, 1754049900001, '{"model":{"id":"MiniMax-M4"},"cost":0.01,"tokens":{"input":10,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}');
INSERT INTO session_message VALUES ('msg_v2_user', 'ses_v2', 'user', 0, 1754049899000, '{"text":"hi"}');
INSERT INTO session_message SELECT id, session_id, 'assistant', 9, time_created, data FROM message WHERE json_extract(data, '$.role') = 'assistant' LIMIT 1;`)
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]Record{}
	for _, r := range got {
		if _, dup := keys[r.DedupKey]; dup {
			t.Errorf("%s counted twice", r.DedupKey)
		}
		keys[r.DedupKey] = r
	}
	if r, ok := keys["opencode/msg_v2"]; !ok || r.Model != "MiniMax-M4" || r.Cost != 0.03 || r.Session != "opencode/ses_v2" {
		t.Errorf("2.x turn = %+v (found %v)", r, ok)
	}
	if r := keys["opencode/msg_v2_kid"]; r.Session != "opencode/ses_v2" {
		t.Errorf("2.x child spend attributed to %q", r.Session)
	}
	if _, ok := keys["opencode/msg_v2_user"]; ok {
		t.Error("a user turn was billed")
	}
}

func copyFixture(t *testing.T, name, dest string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dest, string(data))
}

// OpenCode sub-agents spawn sub-agents; their spend belongs to the session
// the user sees, the root, in both the 1.x and 2.x tables.
func TestScanUsageOpenCodeGrandchildSessionBillsTheRoot(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	execDB(t, dbPath, `INSERT INTO session (id, parent_id) VALUES ('ses_child', 'ses_db_1'), ('ses_grand', 'ses_child');
INSERT INTO message VALUES ('msg_g', 'ses_grand', 1754049800000, '{"role":"assistant","modelID":"MiniMax-M3","cost":0,"tokens":{"input":10,"output":5,"cache":{"read":0,"write":0}}}');
CREATE TABLE session_v2 (id text primary key, parent_id text);
CREATE TABLE session_message (id text primary key, session_id text, type text, seq integer, time_created integer, data text);
INSERT INTO session_v2 VALUES ('ses_v2', null), ('ses_v2_child', 'ses_v2'), ('ses_v2_grand', 'ses_v2_child');
INSERT INTO session_message VALUES ('msg_v2_g', 'ses_v2_grand', 'assistant', 1, 1754049900000, '{"model":{"id":"MiniMax-M4"},"cost":0.01,"tokens":{"input":10,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}');`)
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"opencode/msg_g": "opencode/ses_db_1", "opencode/msg_v2_g": "opencode/ses_v2"}
	for _, r := range got {
		if s, ok := want[r.DedupKey]; ok {
			if r.Session != s {
				t.Errorf("%s billed to %q, want %q", r.DedupKey, r.Session, s)
			}
			delete(want, r.DedupKey)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing records: %v", want)
	}
}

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
	"time"
)

// fakeHome builds a home directory laid out like the real CLIs' storage and
// points every relevant env var at it, so ScanUsage is hermetic.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_HOME", filepath.Join(home, ".config", "swrm"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("SWRM_OFFLINE", "1") // never fetch the pricing table in tests
	return home
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func claudeLine(reqID, model string, in, out int) string {
	return `{"type":"assistant","requestId":"` + reqID + `","timestamp":"2026-08-01T10:00:00Z",` +
		`"message":{"id":"m-` + reqID + `","model":"` + model + `","usage":{` +
		`"input_tokens":` + itoa(in) + `,"output_tokens":` + itoa(out) + `}}}`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestScanUsageCoversAllThreeClients(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s1.jsonl"),
		claudeLine("r1", "claude-opus-4", 1000, 100)+"\n")
	writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "08", "01", "rollout-x.jsonl"),
		`{"timestamp":"2026-08-01T10:00:00Z","type":"turn_context","payload":{"model":"gpt-5"}}`+"\n"+
			`{"timestamp":"2026-08-01T10:01:00Z","type":"event_msg","payload":{"type":"token_count",`+
			`"info":{"total_token_usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":50}}}}`+"\n")
	writeFile(t, filepath.Join(home, ".local", "share", "opencode", "storage", "message", "ses1", "m1.json"),
		`{"role":"assistant","modelID":"glm-4.6","cost":0.42,"time":{"created":1754049600000},`+
			`"tokens":{"input":200,"output":20,"cache":{"read":0,"write":0}}}`)

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byClient := map[string]int{}
	for _, r := range got {
		byClient[r.Client]++
	}
	for _, c := range []string{"claude", "codex", "opencode"} {
		if byClient[c] == 0 {
			t.Errorf("no records for %s (got %v)", c, byClient)
		}
	}
}

// Cost is shown against the session that spent it, so every record has to
// carry a key that matches what the adapters report. The keys are derived
// from each CLI's path layout rather than its file contents; if a layout
// changes, this is what says so.
func TestScanUsageAttributesRecordsToSessions(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "abc-123.jsonl"),
		claudeLine("r1", "claude-opus-4", 1000, 100)+"\n")
	// The trailing uuid is the same id the rollout's own session_meta holds.
	writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "08", "01",
		"rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl"),
		`{"timestamp":"2026-08-01T10:00:00Z","type":"turn_context","payload":{"model":"gpt-5"}}`+"\n"+
			`{"timestamp":"2026-08-01T10:01:00Z","type":"event_msg","payload":{"type":"token_count",`+
			`"info":{"total_token_usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":50}}}}`+"\n")
	writeFile(t, filepath.Join(home, ".local", "share", "opencode", "storage", "message", "ses_xyz", "m1.json"),
		`{"role":"assistant","modelID":"glm-4.6","cost":0.42,"time":{"created":1754049600000},`+
			`"tokens":{"input":200,"output":20,"cache":{"read":0,"write":0}}}`)

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range got {
		if r.Session == "" {
			t.Errorf("a %s record carries no session key: %+v", r.Client, r)
			continue
		}
		seen[r.Session] = true
	}
	for _, want := range []string{
		"claude/abc-123",
		"codex/019fc239-d378-7ca1-872e-e2567640b2fd",
		"opencode/ses_xyz",
	} {
		if !seen[want] {
			t.Errorf("no records attributed to %q (saw %v)", want, keysOf(seen))
		}
	}

	costs, err := CostBySession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(costs) != 3 {
		t.Errorf("CostBySession returned %d sessions, want 3: %v", len(costs), costs)
	}
	if costs["opencode/ses_xyz"] != 0.42 {
		t.Errorf("opencode cost = %v, want the 0.42 its own record reports", costs["opencode/ses_xyz"])
	}
}

// A rollout filename without the trailing uuid must produce no key rather
// than a wrong one — an unattributed cost is recoverable, a misattributed
// one is not.
func TestScanUsageLeavesUnrecognisedPathsUnattributed(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "08", "01", "rollout-x.jsonl"),
		`{"timestamp":"2026-08-01T10:00:00Z","type":"turn_context","payload":{"model":"gpt-5"}}`+"\n"+
			`{"timestamp":"2026-08-01T10:01:00Z","type":"event_msg","payload":{"type":"token_count",`+
			`"info":{"total_token_usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":50}}}}`+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("the record itself was dropped; only its attribution should be")
	}
	for _, r := range got {
		if r.Session != "" {
			t.Errorf("guessed a session key %q from an unrecognised filename", r.Session)
		}
	}
	costs, _ := CostBySession(context.Background())
	if len(costs) != 0 {
		t.Errorf("unattributed spend appeared in CostBySession: %v", costs)
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Subagent transcripts repeat the parent's requestId. Counting both would
// silently inflate every cost swrm reports.
func TestScanUsageDedupsAcrossFilesByRequestID(t *testing.T) {
	home := fakeHome(t)
	shared := claudeLine("dup-1", "claude-opus-4", 1000, 100)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "parent.jsonl"),
		shared+"\n"+claudeLine("only-parent", "claude-opus-4", 10, 1)+"\n")
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "subagent.jsonl"),
		shared+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, r := range got {
		seen[r.DedupKey]++
	}
	if seen["dup-1"] != 1 {
		t.Errorf("requestId dup-1 counted %d times, want 1 — costs would be inflated", seen["dup-1"])
	}
	if seen["only-parent"] != 1 {
		t.Errorf("unique record lost: %v", seen)
	}
}

// Streaming writes several cumulative lines per response; only the last is
// the real total.
func TestScanUsageKeepsLastEntryPerRequest(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		claudeLine("r1", "claude-opus-4", 1000, 10)+"\n"+
			claudeLine("r1", "claude-opus-4", 1000, 500)+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d records, want 1", len(got))
	}
	if got[0].Output != 500 {
		t.Errorf("output = %d, want 500 (the last cumulative line, not the first)", got[0].Output)
	}
}

func TestScanUsageSkipsSyntheticModel(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		claudeLine("r1", "<synthetic>", 1000, 100)+"\n"+
			claudeLine("r2", "claude-opus-4", 10, 1)+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.Model == "<synthetic>" {
			t.Error("synthetic (local, unbilled) response was priced")
		}
	}
	if len(got) != 1 {
		t.Errorf("got %d records, want 1", len(got))
	}
}

// The incremental cache is the difference between a 0.5s and a 0.05s stats
// run; if it stops being written, nothing fails loudly.
func TestScanUsageCachesAndSkipsRewriteWhenNothingChanged(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		claudeLine("r1", "claude-opus-4", 1000, 100)+"\n")

	first, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(usageCachePath())
	if err != nil {
		t.Fatalf("usage cache not written: %v", err)
	}
	before := st.ModTime()

	time.Sleep(10 * time.Millisecond)
	second, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != len(first) {
		t.Errorf("warm scan returned %d records, cold returned %d", len(second), len(first))
	}
	st2, _ := os.Stat(usageCachePath())
	if !st2.ModTime().Equal(before) {
		t.Error("cache rewritten despite nothing changing")
	}
}

func TestScanUsageEmptyHome(t *testing.T) {
	fakeHome(t)
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("got %d records from an empty home", len(got))
	}
}

func TestScanUsageRespectsContextCancellation(t *testing.T) {
	home := fakeHome(t)
	for i := range 20 {
		writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s"+itoa(i)+".jsonl"),
			claudeLine("r"+itoa(i), "claude-opus-4", 100, 10)+"\n")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ScanUsage(ctx); err == nil {
		t.Error("cancelled context did not stop the scan")
	}
}

func TestFetchAggregatesByClientAndModel(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		claudeLine("r1", "claude-opus-4", 1000, 100)+"\n"+
			claudeLine("r2", "claude-opus-4", 2000, 200)+"\n"+
			claudeLine("r3", "claude-haiku-4-5", 500, 50)+"\n")

	r, err := Fetch(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 2 {
		t.Fatalf("got %d entries, want 2 (one per model)", len(r.Entries))
	}
	// Sorted by cost descending, so opus leads.
	top := r.Entries[0]
	if top.Model != "claude-opus-4" {
		t.Errorf("top entry = %s, want claude-opus-4", top.Model)
	}
	if top.Input != 3000 || top.Output != 300 || top.MessageCount != 2 {
		t.Errorf("opus aggregate = %+v", top)
	}
	if top.Cost <= 0 {
		t.Error("cost did not resolve — pricing fallback should still produce a rate")
	}
}

func TestScanUsageOpenCodeDatabase(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ocRecs []Record
	for _, r := range got {
		if r.Client == "opencode" {
			ocRecs = append(ocRecs, r)
		}
	}
	if len(ocRecs) != 2 {
		t.Fatalf("got %d opencode records from db, want 2", len(ocRecs))
	}
	for _, r := range ocRecs {
		if r.Session != "opencode/ses_db_1" {
			t.Errorf("record session = %q, want opencode/ses_db_1", r.Session)
		}
		if r.Cost <= 0 {
			t.Errorf("record cost = %v, want > 0", r.Cost)
		}
	}
}

func TestScanUsageClaudeSubagentFiles(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "proj1", "main-sess", "subagents", "agent-sub1.jsonl"),
		claudeLine("sub-req-1", "claude-haiku-4-5", 400, 40)+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d records from subagent, want 1", len(got))
	}
	// Sub-agents are never sessions; their spend belongs to the parent.
	if got[0].Session != "claude/main-sess" {
		t.Errorf("subagent session = %q, want the parent's claude/main-sess", got[0].Session)
	}
}

func TestScanUsageCodexWithoutTurnContext(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "08", "01",
		"rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl"),
		`{"timestamp":"2026-08-01T10:01:00Z","type":"event_msg","payload":{"type":"token_count",`+
			`"info":{"total_token_usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":50}}}}`+"\n"+
			`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d records, want 1", len(got))
	}
	if got[0].Model != "gpt-5" {
		t.Errorf("model = %q, want default gpt-5", got[0].Model)
	}
	if got[0].Messages != 1 {
		t.Errorf("messages = %d, want 1", got[0].Messages)
	}
}

func createOpenCodeDB(t *testing.T, dbPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	_, err = db.Exec(`
CREATE TABLE session (
	id TEXT PRIMARY KEY,
	parent_id TEXT,
	directory TEXT,
	title TEXT,
	time_created INTEGER,
	time_updated INTEGER,
	cost REAL,
	tokens_input INTEGER,
	tokens_output INTEGER,
	tokens_cache_read INTEGER,
	tokens_cache_write INTEGER
);
CREATE TABLE message (
	id TEXT PRIMARY KEY,
	session_id TEXT,
	time_created INTEGER,
	data TEXT
);
INSERT INTO session VALUES ('ses_db_1', NULL, '/tmp/p1', 'DB Session 1', 1754049600000, 1754049700000, 0, 1000, 100, 0, 0);
INSERT INTO message VALUES ('msg_1', 'ses_db_1', 1754049600000, '{"role":"assistant","modelID":"MiniMax-M3","cost":0,"tokens":{"input":1000,"output":100,"cache":{"read":0,"write":0}}}');
INSERT INTO message VALUES ('msg_2', 'ses_db_1', 1754049650000, '{"role":"user","summary":{"title":"Prompt"}}');
INSERT INTO message VALUES ('msg_3', 'ses_db_1', 1754049700000, '{"role":"assistant","modelID":"MiniMax-M3","cost":0.05,"tokens":{"input":500,"output":50,"cache":{"read":0,"write":0}}}');
`)
	if err != nil {
		t.Fatal(err)
	}
}

// cancelAfter reports cancellation once Err has been asked n times.
type cancelAfter struct {
	context.Context
	n int
}

func (c *cancelAfter) Err() error {
	if c.n <= 0 {
		return context.Canceled
	}
	c.n--
	return nil
}

func TestScanUsageCancelledKeepsCompletedWork(t *testing.T) {
	home := fakeHome(t)
	for i := range 5 {
		writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s"+itoa(i)+".jsonl"),
			claudeLine("r"+itoa(i), "claude-opus-4", 100, 10)+"\n")
	}
	if _, err := ScanUsage(&cancelAfter{Context: context.Background(), n: 2}); err == nil {
		t.Fatal("scan was not cancelled")
	}
	c := loadUsageCache()
	if len(c.Files) != 2 {
		t.Errorf("cancelled scan saved %d files, want the 2 parsed before cancellation", len(c.Files))
	}
}

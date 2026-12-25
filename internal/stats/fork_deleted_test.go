// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/pricing"
)

func scanBySession(t *testing.T) map[string][]string {
	t.Helper()
	recs, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string][]string{}
	for _, r := range recs {
		by[r.Session] = append(by[r.Session], r.DedupKey)
	}
	return by
}

func claudeLineAt(reqID string, at time.Time) string {
	return strings.Replace(claudeLine(reqID, "claude-opus-4", 1000, 10), "2026-08-01T10:00:00Z", at.Format(time.RFC3339), 1) + "\n"
}

// A fork repeats its original's responses with their ids and times; the original keeps the cost.
func TestForkDoesNotTakeOverTheOriginalsCost(t *testing.T) {
	t0 := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	r1, r2 := claudeLineAt("r1", at(0)), claudeLineAt("r2", at(1))
	for _, tc := range []struct {
		name             string
		orig, fork       string
		origAge, forkAge time.Duration
		wantOrig         string
	}{
		{"fork used, original left alone", r1 + r2, r1 + r2 + claudeLineAt("r3", at(5)), time.Hour, time.Minute, "r1 r2"},
		{"original resumed after the fork", r1 + r2 + claudeLineAt("r4", at(9)), r1 + r2 + claudeLineAt("r3", at(5)), time.Minute, time.Hour, "r1 r2 r4"},
		{"fork of a compacted session starts later", r1 + r2 + claudeLineAt("r4", at(9)), r2, time.Minute, time.Hour, "r1 r2 r4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(fakeHome(t), ".claude", "projects", "p1")
			// "a-fork" sorts first, so a tie broken by path would bill the fork.
			for name, f := range map[string]struct {
				body string
				age  time.Duration
			}{"orig": {tc.orig, tc.origAge}, "a-fork": {tc.fork, tc.forkAge}} {
				p := filepath.Join(dir, name+".jsonl")
				writeFile(t, p, f.body)
				when := time.Now().Add(-f.age)
				if err := os.Chtimes(p, when, when); err != nil {
					t.Fatal(err)
				}
			}
			if by := scanBySession(t); strings.Join(by["claude/orig"], " ") != tc.wantOrig {
				t.Errorf("billed per session: %v, want orig = %s", by, tc.wantOrig)
			}
		})
	}
}

// A sub-agent's transcript can repeat a request of its parent and start
// before the parent's next one; the parent's record is still the one counted.
func TestSubagentFileDoesNotWinOverItsParent(t *testing.T) {
	proj := filepath.Join(fakeHome(t), ".claude", "projects", "p1")
	t0 := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	writeFile(t, filepath.Join(proj, "main", "subagents", "agent-a.jsonl"), claudeLineAt("shared", t0))
	writeFile(t, filepath.Join(proj, "main.jsonl"),
		strings.Replace(claudeLineAt("shared", t0.Add(time.Second)), `"output_tokens":10`, `"output_tokens":99`, 1))
	recs, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Output != 99 {
		t.Errorf("got %+v, want the parent's record alone", recs)
	}
}

// OpenCode keeps every session in one database: deleting a session removed
// its rows, and the next scan removed its spend.
func TestDeletedOpenCodeSessionKeepsItsSpend(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	if by := scanBySession(t); len(by["opencode/ses_db_1"]) != 2 {
		t.Fatalf("first scan: %v", by)
	}
	execDB(t, dbPath, `DELETE FROM message; DELETE FROM session;
INSERT INTO session (id) VALUES ('ses_new');
INSERT INTO message VALUES ('msg_new', 'ses_new', 1754049900000, '{"role":"assistant","modelID":"MiniMax-M3","cost":0.5,"tokens":{"input":5,"output":5,"cache":{"read":0,"write":0}}}');`)
	for run := range 2 {
		by := scanBySession(t)
		if len(by["opencode/ses_db_1"]) != 2 || len(by["opencode/ses_new"]) != 1 {
			t.Errorf("scan %d after the delete: %v", run+2, by)
		}
	}

	// An older build's cache is rescanned; what the database lost must survive that too.
	old := loadUsageCache()
	old.Version = usageCacheVersion - 1
	if err := saveUsageCache(old); err != nil {
		t.Fatal(err)
	}
	if by := scanBySession(t); len(by["opencode/ses_db_1"]) != 2 || len(by["opencode/ses_new"]) != 1 {
		t.Errorf("after a cache version bump: %v", by)
	}
}

// The 1.x to 2.x migration copies a message under the same id into a second
// table, and may drop the first; either way it is one response.
func TestOpenCodeMigrationDoesNotCountCarriedRecordsTwice(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	want := scanBySession(t)["opencode/ses_db_1"]
	execDB(t, dbPath, `CREATE TABLE session_v2 (id text primary key, parent_id text);
CREATE TABLE session_message (id text primary key, session_id text, type text, seq integer, time_created integer, data text);
INSERT INTO session_v2 VALUES ('ses_db_1', null);
INSERT INTO session_message SELECT id, session_id, 'assistant', 1, time_created, data FROM message WHERE json_extract(data, '$.role') = 'assistant';`)
	for _, step := range []string{"", "DELETE FROM message", "DELETE FROM session_message"} {
		if step != "" {
			execDB(t, dbPath, step)
		}
		if got := scanBySession(t)["opencode/ses_db_1"]; len(got) != len(want) {
			t.Errorf("after %q: %v, want %v once each", step, got, want)
		}
	}
}

// Another process can save a message this scan never saw before its session
// is deleted; saving must not drop it.
func TestUsageSaveKeepsOpenCodeRecordsOnlyOnDisk(t *testing.T) {
	fakeHome(t)
	const db = "/x/opencode/opencode.db"
	save := func(c *usageCache) {
		t.Helper()
		if err := mergeSaveUsageCache(c); err != nil {
			t.Fatal(err)
		}
	}
	cacheOf := func(keys ...string) *usageCache {
		cf := usageCacheFile{Fingerprint: "x"}
		for _, k := range keys {
			cf.Records = append(cf.Records, Record{Client: "opencode", DedupKey: k})
		}
		return &usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{db: cf}}
	}
	save(cacheOf("opencode/a", "opencode/gone"))
	save(cacheOf("opencode/a", "opencode/b"))
	if got := loadUsageCache().Files[db].Records; len(got) != 3 {
		t.Errorf("records on disk = %+v, want a, b and gone", got)
	}
}

// Past the model's long-context threshold every token of the response bills
// at the long rate, and the prompt counts what it read from and wrote to cache.
func TestPriceUsesLongContextRatesByPromptSize(t *testing.T) {
	seedPrices(t, map[string]pricing.Rates{"m": {Input: 1e-6, Output: 1e-6, CacheRead: 1e-6, CacheWrite: 1e-6,
		Tiers: []pricing.Tier{{Above: 100_000, Rates: pricing.Rates{Input: 5e-6, Output: 5e-6, CacheRead: 5e-6, CacheWrite: 5e-6}}}}})
	pc := pricer{}
	if got := pc.price(Record{Model: "m", Input: 10_000, CacheRead: 80_000, CacheWrite: 10_000, Output: 50_000}); !approx(got, 0.15) {
		t.Errorf("100k prompt = %v, want 0.15 at the base rate", got)
	}
	if got := pc.price(Record{Model: "m", Input: 10_000, CacheRead: 80_000, CacheWrite: 10_001, Output: 50_000}); !approx(got, 0.750005) {
		t.Errorf("100,001 prompt = %v, want 0.750005 at the long rate", got)
	}
}

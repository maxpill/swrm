// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/pricing"
)

func seedPrices(t *testing.T, models map[string]pricing.Rates) {
	t.Helper()
	pricing.SeedForTest(models)
	t.Cleanup(func() { pricing.SeedForTest(nil) })
}

// Claude deletes transcripts after cleanupPeriodDays; the cache is then the
// only record that spend ever happened.
func TestScanUsageKeepsRecordsOfDeletedTranscripts(t *testing.T) {
	home := fakeHome(t)
	p := filepath.Join(home, ".claude", "projects", "p1", "s1.jsonl")
	writeFile(t, p, claudeLine("r1", "claude-opus-4", 1000, 100)+"\n")
	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := ScanUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Session != "claude/s1" {
			t.Fatalf("deleted transcript's usage lost: %+v", got)
		}
	}
}

// A version bump rescans what exists but must not discard what cannot be
// rescanned.
func TestLoadUsageCacheMigratesDeletedFilesAcrossVersions(t *testing.T) {
	home := fakeHome(t)
	live := filepath.Join(home, ".claude", "projects", "p1", "live.jsonl")
	writeFile(t, live, claudeLine("r-live", "claude-opus-4", 10, 1)+"\n")
	old := usageCache{Version: usageCacheMinMigratable, Files: map[string]usageCacheFile{
		filepath.Join(home, "gone.jsonl"): {Fingerprint: "x", Records: []Record{
			{Client: "claude", Model: "claude-opus-4", Input: 1000, Cost: 99, DedupKey: "r-gone"},
		}},
		filepath.Join(home, "gone-oc.json"): {Fingerprint: "x", Records: []Record{
			{Client: "opencode", Model: "glm-4.6", Input: 10, Cost: 0.5},
		}},
		live: {Fingerprint: "stale", Records: []Record{{Client: "claude", Cost: 1000}}},
	}}
	data, _ := json.Marshal(old)
	writeFile(t, legacyUsageCachePath(), string(data))

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]Record{}
	for _, r := range got {
		keys[r.Client+"/"+r.DedupKey] = r
	}
	if len(got) != 3 {
		t.Fatalf("got %d records, want gone claude + gone opencode + rescanned live: %+v", len(got), got)
	}
	if r := keys["claude/r-gone"]; r.Cost == 99 || r.Cost <= 0 {
		t.Errorf("migrated claude record cost = %v, want repriced from tokens", r.Cost)
	}
	if r := keys["opencode/"]; r.Cost != 0.5 {
		t.Errorf("migrated opencode vendor cost = %v, want 0.5 kept", r.Cost)
	}
	if r := keys["claude/r-live"]; r.Input != 10 {
		t.Errorf("existing file not rescanned: %+v", r)
	}
}

// Prices are applied at read time, so a pricing refresh reaches files the
// cache already holds.
func TestScanUsageRepricesCachedRecords(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		claudeLine("r1", "claude-opus-4", 1_000_000, 0)+"\n")
	seedPrices(t, map[string]pricing.Rates{"claude-opus-4": {Input: 1e-6}})
	first, _ := ScanUsage(context.Background())
	seedPrices(t, map[string]pricing.Rates{"claude-opus-4": {Input: 2e-6}})
	second, _ := ScanUsage(context.Background())
	if !approx(first[0].Cost, 1) || !approx(second[0].Cost, 2) {
		t.Errorf("costs = %v then %v, want 1 then 2", first[0].Cost, second[0].Cost)
	}
}

// The JSON cache holds the only record of spend in transcripts the vendor
// deleted, so moving to gob must carry it across, then retire the JSON.
func TestUsageCacheMigratesFromJSONToGob(t *testing.T) {
	home := fakeHome(t)
	gone := filepath.Join(home, "gone.jsonl")
	legacy := usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{
		gone: {Fingerprint: "x", Gone: true, Records: []Record{
			{Client: "claude", Model: "claude-opus-4", Input: 1000, DedupKey: "r-gone"},
		}},
	}}
	data, _ := json.Marshal(legacy)
	writeFile(t, legacyUsageCachePath(), string(data))

	for run := 1; run <= 2; run++ {
		got, err := ScanUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].DedupKey != "r-gone" {
			t.Fatalf("run %d: gone usage lost: %+v", run, got)
		}
	}
	if _, err := os.Stat(usageCachePath()); err != nil {
		t.Errorf("gob cache not written: %v", err)
	}
	if _, err := os.Stat(legacyUsageCachePath()); !os.IsNotExist(err) {
		t.Errorf("legacy JSON still in place (err=%v); it would be re-read", err)
	}
	if _, err := os.Stat(legacyUsageCachePath() + ".migrated"); err != nil {
		t.Errorf("legacy JSON not kept as .migrated: %v", err)
	}
}

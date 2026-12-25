// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"database/sql"
	"encoding/gob"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
)

func TestSubagentCostLandsOnTheParentSession(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "proj1", "main-sess.jsonl"),
		claudeLine("parent-req", "claude-opus-4", 1000, 100)+"\n")
	writeFile(t, filepath.Join(home, ".claude", "projects", "proj1", "main-sess", "subagents", "agent-sub1.jsonl"),
		claudeLine("sub-req", "claude-haiku-4-5", 400, 40)+"\n")

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d records, want 2", len(got))
	}
	for _, r := range got {
		if r.Session != "claude/main-sess" {
			t.Errorf("record %s attributed to %q, want claude/main-sess", r.DedupKey, r.Session)
		}
	}
}

func TestDedupIsDeterministicWhenMtimesTie(t *testing.T) {
	home := fakeHome(t)
	shared := claudeLine("dup-1", "claude-opus-4", 1000, 100)
	a := filepath.Join(home, ".claude", "projects", "p1", "a.jsonl")
	b := filepath.Join(home, ".claude", "projects", "p1", "b.jsonl")
	writeFile(t, a, shared+"\n")
	writeFile(t, b, shared+"\n")
	when := time.Now().Add(-time.Hour)
	for _, p := range []string{a, b} {
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 30 {
		got, err := ScanUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Session != "claude/a" {
			t.Fatalf("run %d: got %+v, want the single record of claude/a every time", i, got)
		}
	}
}

func TestOversizedLineKeepsTheFilesSpend(t *testing.T) {
	home := fakeHome(t)
	path := filepath.Join(home, ".claude", "projects", "p1", "big.jsonl")
	writeFile(t, path, claudeLine("r1", "claude-opus-4", 10, 1)+"\n"+strings.Repeat("x", 9*1024*1024)+"\n"+
		claudeLine("r2", "claude-opus-4", 20, 2)+"\n")

	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := loadUsageCache().Files[path]; len(got.Records) != 2 {
		t.Errorf("a line past the old scanner cap lost the file's spend: %+v", got)
	}
}

func TestMalformedOpenCodeRowDoesNotHideTheRest(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	createOpenCodeDB(t, dbPath)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`insert into message values ('m_bad', 'ses_db_1', 1, 'not json at all')`); err != nil {
		t.Fatal(err)
	}

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range got {
		if r.Client == "opencode" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("got %d opencode records, want the 2 valid ones", n)
	}
}

func TestOpenCodeWALCommitsAreSeen(t *testing.T) {
	home := fakeHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(dbPath)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	msg := func(id string, tokens int) {
		t.Helper()
		data := `{"role":"assistant","modelID":"glm-4.6","cost":0.5,"time":{"created":1754049600000},` +
			`"tokens":{"input":` + itoa(tokens) + `,"output":1,"cache":{"read":0,"write":0}}}`
		if _, err := db.Exec(`insert into message values (?, 'ses_w', 1, ?)`, id, data); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`create table message (id text primary key, session_id text, time_created integer, data text)`); err != nil {
		t.Fatal(err)
	}
	msg("m1", 10)

	first, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Still in the -wal file: the main database file is untouched, so only a
	// WAL-aware fingerprint can notice.
	msg("m2", 20)
	if _, err := os.Stat(dbPath + "-wal"); err != nil {
		t.Skipf("no -wal file to test against: %v", err)
	}
	second, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 2 {
		t.Errorf("records before/after a WAL-only commit = %d/%d, want 1/2", len(first), len(second))
	}
}

func TestDaysBucketInLocalTimeForEveryClient(t *testing.T) {
	home := fakeHome(t)
	old := time.Local
	time.Local = time.FixedZone("plus5", 5*3600)
	t.Cleanup(func() { time.Local = old })

	// 23:30Z is already the next day five hours east of UTC. Recent, so the
	// day falls inside the sparkline window that ends today.
	at := time.Now().UTC().AddDate(0, 0, -3).Truncate(24 * time.Hour).Add(23*time.Hour + 30*time.Minute)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		strings.Replace(claudeLine("r1", "claude-opus-4", 1000, 100), "2026-08-01T10:00:00Z", at.Format(time.RFC3339), 1)+"\n")

	r, err := Fetch(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := at.In(time.Local).Format(time.DateOnly)
	var got []string
	for _, d := range r.Daily {
		if d.Cost > 0 {
			got = append(got, d.Day)
		}
	}
	if len(got) != 1 || got[0] != want {
		t.Errorf("cost on days %v, want only local day %s", got, want)
	}
}

func TestPartialReparseKeepsPreviousCachedEntry(t *testing.T) {
	home := fakeHome(t)
	path := filepath.Join(home, ".claude", "projects", "p1", "big.jsonl")
	writeFile(t, path, claudeLine("r1", "claude-opus-4", 10, 1)+"\n")
	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}

	writeFile(t, path, claudeLine("r1", "claude-opus-4", 10, 1)+"\n"+claudeLine("r2", "claude-opus-4", 20, 2)+"\n")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := loadUsageCache().Files[path]; len(got.Records) != 1 {
		t.Errorf("a partial re-parse discarded the previous good entry: %+v", got)
	}
}

func TestUsageSaveCarriesGoneEntriesFromDisk(t *testing.T) {
	fakeHome(t)
	gone := "/vendor/deleted.jsonl"
	disk := &usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{
		gone: {Fingerprint: "x", Gone: true, Records: []Record{{Client: "claude", Cost: 1}}},
	}}
	if err := saveUsageCache(disk); err != nil {
		t.Fatal(err)
	}
	mine := &usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{}}
	if err := mergeSaveUsageCache(mine); err != nil {
		t.Fatal(err)
	}
	if got := loadUsageCache().Files[gone]; !got.Gone || len(got.Records) != 1 {
		t.Errorf("Gone entry written by another process was dropped: %+v", got)
	}
}

func TestScanUsageReadsOpenCodeProfileDataDir(t *testing.T) {
	fakeHome(t)
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "opencode", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	createOpenCodeDB(t, filepath.Join(p.Home, "opencode", "opencode.db"))

	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Error("a profile's <Home>/opencode/opencode.db was not scanned")
	}
}

func TestScanUsageKeepsDefaultHomesWhenEnvHomesAreSet(t *testing.T) {
	home := fakeHome(t)
	path := filepath.Join(home, ".claude", "projects", "p1", "a.jsonl")
	writeFile(t, path, claudeLine("r1", "claude-opus-4", 10, 1)+"\n")
	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}

	other := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	writeFile(t, filepath.Join(other, "projects", "p2", "b.jsonl"), claudeLine("r2", "claude-opus-4", 20, 2)+"\n")
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("got %d records, want the default home's and the env home's", len(got))
	}
	if loadUsageCache().Files[path].Gone {
		t.Error("default-home spend was marked Gone because CLAUDE_CONFIG_DIR was set")
	}
}

func TestCorruptUsageCacheIsKeptAside(t *testing.T) {
	fakeHome(t)
	if err := os.MkdirAll(config.CacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usageCachePath(), []byte("not gob"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeSaveUsageCache(loadUsageCache()); err != nil {
		t.Fatal(err)
	}
	aside, _ := filepath.Glob(usageCachePath() + ".corrupt-*")
	if len(aside) != 1 {
		t.Fatalf("corrupt cache not kept aside: %v", aside)
	}
	if st, err := os.Stat(usageCachePath()); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("fresh cache = %v, %v; want a 0600 file", st, err)
	}
}

func TestNewerUsageCacheIsNotOverwritten(t *testing.T) {
	fakeHome(t)
	newer := &usageCache{Version: usageCacheVersion + 1, Files: map[string]usageCacheFile{
		"/gone.jsonl": {Gone: true, Records: []Record{{Client: "claude", Cost: 1}}},
	}}
	if err := saveUsageCache(newer); err != nil {
		t.Fatal(err)
	}
	if err := mergeSaveUsageCache(&usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{}}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(usageCachePath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var got usageCache
	if err := gob.NewDecoder(f).Decode(&got); err != nil || got.Version != usageCacheVersion+1 {
		t.Fatalf("a newer build's cache was overwritten: version %d, %v", got.Version, err)
	}
}

// A parser panic becomes that file's error rather than a crash of the whole scan.
func TestParserPanicIsThatFilesError(t *testing.T) {
	records, err := parseSafely(func(string) ([]Record, error) { panic("index out of range") }, "/x.jsonl")
	if err == nil || records != nil || !strings.Contains(err.Error(), "/x.jsonl") {
		t.Fatalf("records %v, err %v", records, err)
	}
	if records, err := parseSafely(func(string) ([]Record, error) { return []Record{{}}, nil }, "/y.jsonl"); err != nil || len(records) != 1 {
		t.Fatalf("records %v, err %v", records, err)
	}
}

// Saving a cache loaded from usage.gob and unchanged since does not decode the file again;
// a save by another process in between is merged.
func TestUsageSaveDecodesTheFileOnlyWhenItChangedSinceLoad(t *testing.T) {
	fakeHome(t)
	mine := usageCacheFile{Fingerprint: "1", Records: []Record{{Client: "claude"}}}
	if err := saveUsageCache(&usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{"/a.jsonl": mine}}); err != nil {
		t.Fatal(err)
	}
	c := loadUsageCache()
	st, err := os.Stat(usageCachePath())
	if err != nil {
		t.Fatal(err)
	}
	// Same size and mtime but no longer gob: only a decode would notice.
	if err := os.WriteFile(usageCachePath(), make([]byte, st.Size()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(usageCachePath(), st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := mergeSaveUsageCache(c); err != nil {
		t.Fatal(err)
	}
	if aside, _ := filepath.Glob(usageCachePath() + ".corrupt-*"); len(aside) != 0 {
		t.Fatalf("the file was decoded again although unchanged: %v", aside)
	}
	if got := loadUsageCache().Files["/a.jsonl"]; len(got.Records) != 1 {
		t.Fatalf("saved cache lost its entry: %+v", got)
	}

	c = loadUsageCache()
	gone := usageCacheFile{Fingerprint: "2", Gone: true, Records: []Record{{Client: "claude", Cost: 1}}}
	time.Sleep(10 * time.Millisecond)
	if err := saveUsageCache(&usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{"/a.jsonl": mine, "/gone.jsonl": gone}}); err != nil {
		t.Fatal(err)
	}
	if err := mergeSaveUsageCache(c); err != nil {
		t.Fatal(err)
	}
	if got := loadUsageCache().Files["/gone.jsonl"]; !got.Gone {
		t.Errorf("a Gone entry saved since load was dropped: %+v", got)
	}
}

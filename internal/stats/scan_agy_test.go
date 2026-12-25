// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/pricing"
	"github.com/maxpill/swrm/internal/variant"
)

func pbVarint(field uint64, v uint64) []byte {
	b := binary.AppendUvarint(nil, field<<3)
	return binary.AppendUvarint(b, v)
}

func pbBytes(field uint64, p []byte) []byte {
	b := binary.AppendUvarint(nil, field<<3|2)
	b = binary.AppendUvarint(b, uint64(len(p)))
	return append(b, p...)
}

func agyGenRow(id, slug string, in, out, cr uint64) []byte {
	usage := append(pbVarint(2, in), pbVarint(3, out)...)
	usage = append(usage, pbVarint(5, cr)...)
	usage = append(usage, pbBytes(7, []byte(id))...)
	return pbBytes(1, append(pbBytes(4, usage), pbBytes(19, []byte(slug))...))
}

func writeAgyConv(t *testing.T, agyHome, id string, rows ...[]byte) {
	t.Helper()
	path := filepath.Join(agyHome, "conversations", id+".db")
	writeFile(t, path, "")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		"create table steps (idx integer primary key, step_type integer not null default 0, step_payload blob)",
		"create table gen_metadata (idx integer primary key, data blob, size integer)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range rows {
		if _, err := db.Exec("insert into gen_metadata values (?, ?, ?)", i, r, len(r)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScanUsageReadsAntigravityConversations(t *testing.T) {
	home := fakeHome(t)
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "antigravity", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	seedPrices(t, map[string]pricing.Rates{"gemini-3.7-flash": {Input: 1e-6, Output: 2e-6, CacheRead: 1e-7}})
	def := filepath.Join(home, ".gemini", "antigravity-cli")
	prof := filepath.Join(p.Home, ".gemini", "antigravity-cli")
	writeAgyConv(t, def, "root", agyGenRow("r1", "gemini-3.7-flash", 1000, 100, 500))
	writeAgyConv(t, def, "child", agyGenRow("r2", "gemini-3.7-flash", 10, 5, 0))
	writeAgyConv(t, prof, "other", agyGenRow("r1", "gemini-3.7-flash", 1000, 100, 500), agyGenRow("r3", "gemini-4-helium", 7, 3, 0))
	sum := filepath.Join(def, "conversation_summaries.db")
	writeFile(t, sum, "")
	db, err := sql.Open("sqlite", sum)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		`create table conversation_summaries (conversation_id text, title text not null default "", preview text not null default "",
			last_modified_time datetime not null, last_user_input_time datetime not null, workspace_uris text not null,
			parent_conversation_id text not null default "", raw_summary blob)`,
		`insert into conversation_summaries values ('root', '', '', '', '', '', '', null), ('child', '', '', '', '', '', 'root', null)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	var got []Record
	for range 2 {
		if got, err = ScanUsage(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	bySess := map[string]Record{}
	n := 0
	for _, r := range got {
		if r.Client != "antigravity" {
			continue
		}
		n++
		agg := bySess[r.Session]
		agg.Input += r.Input
		agg.Cost += r.Cost
		agg.Estimated = agg.Estimated || r.Estimated
		bySess[r.Session] = agg
	}
	if n != 3 {
		t.Fatalf("response id r1 counts once across homes: %d records %+v", n, got)
	}
	if r := bySess["antigravity/root"]; r.Input != 1010 || r.Estimated || !approx(r.Cost, 1010e-6+100*2e-6+500e-7+5*2e-6) {
		t.Errorf("sub-agent spend rolls up to the root, priced from the table: %+v", r)
	}
	if r := bySess["antigravity/other"]; r.Input != 7 || !r.Estimated {
		t.Errorf("an unknown gemini-4 model is a family estimate: %+v", r)
	}
}

// An older agy database has no gen_metadata. It is cached as holding no
// spend, not re-read on every scan, rewriting usage.gob each time.
func TestScanUsageCachesAgyConversationsWithoutGenMetadata(t *testing.T) {
	home := fakeHome(t)
	path := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "old.db")
	writeFile(t, path, "")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("create table steps (idx integer primary key, step_type integer not null default 0, step_payload blob)"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(usageCachePath())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := ScanUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st2, _ := os.Stat(usageCachePath()); !st2.ModTime().Equal(st.ModTime()) {
		t.Error("usage.gob rewritten although nothing changed")
	}
	pst, _ := os.Stat(path)
	if got, ok := loadUsageCache().Files[path]; !ok || got.Fingerprint != adapter.DBFingerprint(path, pst) {
		t.Errorf("not cached under its fingerprint: %+v, %v", got, ok)
	}
}

// agySummaries creates an agy home's conversation_summaries.db and inserts
// one (id, parent, raw_summary) row per entry of rows.
func agySummaries(t *testing.T, agyHome string, rows ...[3]any) {
	t.Helper()
	sum := filepath.Join(agyHome, "conversation_summaries.db")
	if _, err := os.Stat(sum); err != nil {
		writeFile(t, sum, "")
		execDB(t, sum, `create table conversation_summaries (conversation_id text, title text not null default "", preview text not null default "",
			last_modified_time datetime not null default "", last_user_input_time datetime not null default "", workspace_uris text not null default "",
			parent_conversation_id text not null default "", raw_summary blob)`)
	}
	db, err := sql.Open("sqlite", sum)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, r := range rows {
		if _, err := db.Exec("insert into conversation_summaries (conversation_id, parent_conversation_id, raw_summary) values (?, ?, ?)", r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
	}
}

func agySessions(t *testing.T) map[string]int64 {
	t.Helper()
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range got {
		if r.Client == "antigravity" {
			out[r.Session] += r.Input
		}
	}
	return out
}

// A sub-agent's summary row can land after its last write. Its spend moves to
// the root once the row is there, without the child's database changing.
func TestScanUsageAppliesAnAgyParentThatLandsLater(t *testing.T) {
	home := fakeHome(t)
	agy := filepath.Join(home, ".gemini", "antigravity-cli")
	writeAgyConv(t, agy, "root", agyGenRow("r1", "gemini-3.7-flash", 1000, 1, 0))
	writeAgyConv(t, agy, "child", agyGenRow("r2", "gemini-3.7-flash", 10, 1, 0))
	agySummaries(t, agy, [3]any{"root", "", nil})
	if got := agySessions(t); got["antigravity/child"] != 10 {
		t.Fatalf("before its summary row the child is its own: %v", got)
	}
	agySummaries(t, agy, [3]any{"child", "root", nil})
	if got := agySessions(t); got["antigravity/root"] != 1010 || got["antigravity/child"] != 0 {
		t.Errorf("the child's spend did not move to the root: %v", got)
	}
	st, _ := os.Stat(usageCachePath())
	time.Sleep(10 * time.Millisecond)
	if got := agySessions(t); got["antigravity/root"] != 1010 {
		t.Errorf("warm scan: %v", got)
	}
	if st2, _ := os.Stat(usageCachePath()); !st2.ModTime().Equal(st.ModTime()) {
		t.Error("usage.gob rewritten although nothing changed")
	}
}

func agyStep(sec uint64) []byte {
	if sec == 0 {
		return pbBytes(19, []byte("untimed"))
	}
	return pbBytes(5, pbBytes(1, pbVarint(1, sec)))
}

func agyGenRowAt(id string, in uint64, step string) []byte {
	usage := append(pbVarint(2, in), pbBytes(7, []byte(id))...)
	msg := append(pbBytes(4, usage), pbBytes(19, []byte("gemini-3.7-flash"))...)
	msg = append(msg, pbBytes(20, append(pbBytes(1, []byte("last_step_index")), pbBytes(2, []byte(step))...))...)
	return pbBytes(1, msg)
}

// A checkpoint moves the database's mtime. A response no earlier step timed
// takes the next timed step's time, so resuming a conversation leaves its old
// spend where it was.
func TestScanUsageAgyTimeIgnoresTheFileMtime(t *testing.T) {
	home := fakeHome(t)
	agy := filepath.Join(home, ".gemini", "antigravity-cli")
	writeAgyConv(t, agy, "conv", agyGenRowAt("r1", 10, "0"))
	path := filepath.Join(agy, "conversations", "conv.db")
	for i, sec := range []uint64{0, 1790000100} {
		execDB(t, path, "insert into steps values ("+itoa(i)+", 15, x'"+hex.EncodeToString(agyStep(sec))+"')")
	}
	want := time.Unix(1790000100, 0)
	for _, ahead := range []time.Duration{0, 400 * 24 * time.Hour} {
		if ahead > 0 {
			later := time.Now().Add(ahead)
			if err := os.Chtimes(path, later, later); err != nil {
				t.Fatal(err)
			}
		}
		got, err := ScanUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !got[0].Time.Equal(want) {
			t.Fatalf("mtime moved %v: %+v, want the time %v", ahead, got, want)
		}
	}
}

// With no timed step at all a response takes the conversation's creation time
// from its summary, which never moves.
func TestScanUsageAgyUntimedConversationTakesItsCreationTime(t *testing.T) {
	home := fakeHome(t)
	agy := filepath.Join(home, ".gemini", "antigravity-cli")
	writeAgyConv(t, agy, "conv", agyGenRowAt("r1", 10, "0"))
	path := filepath.Join(agy, "conversations", "conv.db")
	execDB(t, path, "insert into steps values (0, 14, x'"+hex.EncodeToString(agyStep(0))+"')")
	created := time.Unix(1780000000, 0)
	agySummaries(t, agy, [3]any{"conv", "", pbBytes(7, pbVarint(1, uint64(created.Unix())))})
	later := time.Now().Add(400 * 24 * time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Time.Equal(created) {
		t.Fatalf("%+v, want the creation time %v", got, created)
	}
}

// A summaries database that cannot be read leaves the conversations parsed
// meanwhile out of the cache, to be read again once it can.
func TestScanUsageDoesNotCacheAgyParsesWhenTheSummariesFail(t *testing.T) {
	home := fakeHome(t)
	agy := filepath.Join(home, ".gemini", "antigravity-cli")
	writeAgyConv(t, agy, "conv", agyGenRow("r1", "gemini-3.7-flash", 10, 1, 0))
	writeFile(t, filepath.Join(agy, "conversation_summaries.db"), "not a database")
	if got := agySessions(t); got["antigravity/conv"] != 10 {
		t.Fatalf("the spend is still reported: %v", got)
	}
	if _, ok := loadUsageCache().Files[filepath.Join(agy, "conversations", "conv.db")]; ok {
		t.Error("a parse with an unreadable summaries index was cached")
	}
}

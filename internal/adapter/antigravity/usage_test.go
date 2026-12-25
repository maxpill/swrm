// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func genRow(id, slug, variant string, in, out, cr int, step string) []byte {
	usage := append(protoVarint(2, in), protoVarint(3, out)...)
	if cr > 0 {
		usage = append(usage, protoVarint(5, cr)...)
	}
	usage = append(usage, protoString(7, id)...)
	msg := append(protoBytes(4, usage), protoString(19, slug)...)
	msg = append(msg, protoBytes(20, append(protoString(1, "last_step_index"), protoString(2, step)...))...)
	row := protoBytes(1, msg)
	if variant != "" {
		row = append(row, protoBytes(3, protoString(28, variant))...)
	}
	return row
}

func TestReadResponseUsage(t *testing.T) {
	home := t.TempDir()
	const id = "99999999-0000-1111-2222-333333333333"
	writeSteps(t, home, id,
		stepRow{userStepType, timed(typedPayload("a prompt long enough"), 1790000000)},
		stepRow{15, []byte("no time here")},
		stepRow{15, timed(typedPayload("later"), 1790000100)},
	)
	path := filepath.Join(home, "conversations", id+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("create table gen_metadata (idx integer primary key, data blob, size integer)"); err != nil {
		t.Fatal(err)
	}
	rows := [][]byte{
		genRow("r0", "gemini-3.8-flash-n", "gemini-3.7-flash-high", 100, 20, 0, "0"),
		genRow("r1", "claude-sonnet-4-6", "", 50, 10, 70, "1"),
		genRow("r2", "gemini-4-helium", "", 5, 1, 9, "2"),
		protoBytes(1, protoString(19, "no-usage")),
	}
	for i, r := range rows {
		if _, err := db.Exec("insert into gen_metadata values (?, ?, ?)", i, r, len(r)); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	got, err := ReadResponseUsage(context.Background(), path, time.Time{})
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if g := got[0]; g.ID != "r0" || g.Model != "gemini-3.7-flash-high" || g.Input != 100 || g.Output != 20 || g.CacheRead != 0 || !g.At.Equal(time.Unix(1790000000, 0)) {
		t.Errorf("r0 %+v", g)
	}
	if g := got[1]; g.Model != "claude-sonnet-4-6" || g.CacheRead != 70 || !g.At.Equal(time.Unix(1790000000, 0)) {
		t.Errorf("r1 takes the newest earlier step time: %+v", g)
	}
	if g := got[2]; g.Model != "gemini-4-helium" || !g.At.Equal(time.Unix(1790000100, 0)) {
		t.Errorf("r2 %+v", g)
	}
}

func TestReadResponseUsageFallsBackToFileTime(t *testing.T) {
	home := t.TempDir()
	const id = "88888888-0000-1111-2222-333333333333"
	writeSteps(t, home, id, stepRow{userStepType, typedPayload("a prompt long enough")})
	path := filepath.Join(home, "conversations", id+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	row := genRow("r0", "gemini-3.8-flash-n", "", 1, 1, 0, "0")
	if _, err := db.Exec("create table gen_metadata (idx integer primary key, data blob, size integer)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("insert into gen_metadata values (0, ?, ?)", row, len(row)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	want := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, want, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadResponseUsage(context.Background(), path, time.Time{})
	if err != nil || len(got) != 1 || !got[0].At.Equal(want) {
		t.Fatalf("%+v %v", got, err)
	}
}

// Older agy databases have no gen_metadata: no billed responses, not a failed read.
func TestReadResponseUsageWithoutGenMetadataIsEmpty(t *testing.T) {
	home := t.TempDir()
	const id = "77777777-0000-1111-2222-333333333333"
	writeSteps(t, home, id, stepRow{userStepType, timed(typedPayload("a prompt long enough"), 1790000000)})
	got, err := ReadResponseUsage(context.Background(), filepath.Join(home, "conversations", id+".db"), time.Time{})
	if err != nil || len(got) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

// One far step index must not size anything by that index.
func TestReadResponseUsageStepTimesAreSparse(t *testing.T) {
	home := t.TempDir()
	const id = "66666666-0000-1111-2222-333333333333"
	writeSteps(t, home, id, stepRow{userStepType, timed(typedPayload("a prompt long enough"), 1790000000)})
	path := filepath.Join(home, "conversations", id+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	const far = 1 << 24
	row := genRow("r0", "gemini-3.8-flash-n", "", 1, 1, 0, "16777216")
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"insert into steps values (?, 15, ?)", []any{far, timed(typedPayload("later"), 1790000100)}},
		{"create table gen_metadata (idx integer primary key, data blob, size integer)", nil},
		{"insert into gen_metadata values (0, ?, ?)", []any{row, len(row)}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got, err := ReadResponseUsage(context.Background(), path, time.Time{})
	runtime.ReadMemStats(&after)
	if err != nil || len(got) != 1 || !got[0].At.Equal(time.Unix(1790000100, 0)) {
		t.Fatalf("%+v %v", got, err)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 64<<20 {
		t.Errorf("allocated %d MB for one step at index %d", n>>20, far)
	}
}

// A response no earlier step timed takes the next timed step's time, else the
// conversation's creation; the file mtime, which every checkpoint moves, is last.
func TestReadResponseUsageTimeOutlivesACheckpoint(t *testing.T) {
	home := t.TempDir()
	const id = "55555555-0000-1111-2222-333333333333"
	writeSteps(t, home, id,
		stepRow{userStepType, typedPayload("a prompt long enough")},
		stepRow{15, timed(typedPayload("later"), 1790000100)},
	)
	path := filepath.Join(home, "conversations", id+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("create table gen_metadata (idx integer primary key, data blob, size integer)"); err != nil {
		t.Fatal(err)
	}
	row := genRow("r0", "gemini-3.8-flash-n", "", 1, 1, 0, "0")
	if _, err := db.Exec("insert into gen_metadata values (0, ?, ?)", row, len(row)); err != nil {
		t.Fatal(err)
	}
	created := time.Unix(1780000000, 0)
	for _, c := range []struct {
		name    string
		steps   string
		created time.Time
		want    time.Time
	}{
		{"next step", "", time.Time{}, time.Unix(1790000100, 0)},
		{"created", "update steps set step_payload = x'00'", created, created},
	} {
		if c.steps != "" {
			if _, err := db.Exec(c.steps); err != nil {
				t.Fatal(err)
			}
		}
		later := time.Now().Add(400 * 24 * time.Hour)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
		got, err := ReadResponseUsage(context.Background(), path, c.created)
		if err != nil || len(got) != 1 || !got[0].At.Equal(c.want) {
			t.Errorf("%s: %+v %v, want %v", c.name, got, err, c.want)
		}
	}
	_ = db.Close()
}

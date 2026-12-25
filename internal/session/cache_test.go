// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestCacheRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "sessions.json")
	c := &Cache{Version: 1, Meta: map[string]*SessionMeta{}}
	c.Sessions = []adapter.Session{
		{CLI: "claude", ID: "a", Title: "one", LastActiveAt: time.Unix(100, 0)},
		{CLI: "codex", ID: "b", Title: "two", LastActiveAt: time.Unix(200, 0)},
	}
	c.Meta["claude/a"] = &SessionMeta{Pinned: true, Tags: []string{"x"}}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 2 {
		t.Fatalf("got %d sessions", len(got.Sessions))
	}
	if m := got.Meta["claude/a"]; m == nil || !m.Pinned || len(m.Tags) != 1 {
		t.Errorf("meta lost: %+v", m)
	}
}

func TestLoadMissingReturnsEmpty(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err == nil {
		t.Error("want error for missing file")
	}
	if c == nil || c.Meta == nil {
		t.Fatal("must still return a usable empty cache")
	}
}

func TestMergeReplacesOnlyOneCLI(t *testing.T) {
	c := &Cache{
		Sessions: []adapter.Session{
			{CLI: "claude", ID: "a", LastActiveAt: time.Unix(100, 0)},
			{CLI: "codex", ID: "b", LastActiveAt: time.Unix(200, 0)},
		},
	}
	c.Merge("claude", []adapter.Session{
		{CLI: "claude", ID: "c", LastActiveAt: time.Unix(300, 0)},
	})
	if len(c.Sessions) != 2 {
		t.Fatalf("got %d sessions, want 2", len(c.Sessions))
	}
	if c.Sessions[0].ID != "c" {
		t.Errorf("not sorted by recency: first = %s", c.Sessions[0].ID)
	}
	for _, s := range c.Sessions {
		if s.CLI == "claude" && s.ID == "a" {
			t.Error("stale claude session survived merge")
		}
	}
}

func TestConcurrentSavesKeepBothPins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	seed := &Cache{Meta: map[string]*SessionMeta{}}
	if err := seed.Save(path); err != nil {
		t.Fatal(err)
	}
	a, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a.Meta["claude/a"] = &SessionMeta{Pinned: true}
	b.Meta["codex/b"] = &SessionMeta{Pinned: true}
	var wg sync.WaitGroup
	for _, c := range []*Cache{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Save(path); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"claude/a", "codex/b"} {
		if m := got.Meta[k]; m == nil || !m.Pinned {
			t.Errorf("pin on %s lost: %+v", k, got.Meta)
		}
	}
}

func TestSaveKeepsDiskMetaForKeysItDidNotChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	seed := &Cache{Meta: map[string]*SessionMeta{"claude/a": {Pinned: true}}}
	if err := seed.Save(path); err != nil {
		t.Fatal(err)
	}
	scanner, _ := Load(path)
	other, _ := Load(path)
	other.Meta["claude/a"].Pinned = false
	other.Meta["claude/b"] = &SessionMeta{Tags: []string{"x"}}
	if err := other.Save(path); err != nil {
		t.Fatal(err)
	}
	scanner.Merge("claude", []adapter.Session{{CLI: "claude", ID: "a"}})
	if err := scanner.Save(path); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(path)
	if m := got.Meta["claude/a"]; m != nil && m.Pinned {
		t.Error("a scan save resurrected an unpin")
	}
	if m := got.Meta["claude/b"]; m == nil || len(m.Tags) != 1 {
		t.Errorf("a scan save dropped another process's tag: %+v", got.Meta)
	}
	if len(got.Sessions) != 1 {
		t.Errorf("scan result not saved: %d sessions", len(got.Sessions))
	}
}

// Two processes editing one session keep each other's edits: a pin here is not
// a claim about the tags.
func TestSaveMergesMetaFieldByField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	seed := &Cache{Meta: map[string]*SessionMeta{"claude/x": {Tags: []string{"old", "kept"}}, "claude/y": {Pinned: true}}}
	if err := seed.Save(path); err != nil {
		t.Fatal(err)
	}
	a, _ := Load(path)
	b, _ := Load(path)
	b.Meta["claude/x"].Tags = []string{"kept", "infra"}
	b.Meta["claude/y"].Tags = []string{"infra"}
	if err := b.Save(path); err != nil {
		t.Fatal(err)
	}
	a.Meta["claude/x"].Pinned = true
	a.Meta["claude/x"].Tags = append(a.Meta["claude/x"].Tags, "mine")
	a.Meta["claude/y"].Pinned = false
	if err := a.Save(path); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(path)
	if m := got.Meta["claude/x"]; m == nil || !m.Pinned || !slices.Equal(m.Tags, []string{"kept", "infra", "mine"}) {
		t.Errorf("claude/x = %+v, want both processes' edits", m)
	}
	if m := got.Meta["claude/y"]; m == nil || m.Pinned || !slices.Equal(m.Tags, []string{"infra"}) {
		t.Errorf("claude/y = %+v, want the unpin and the other process's tag", m)
	}
}

func TestSaveAppliesTrashDropDelta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	seed := &Cache{Meta: map[string]*SessionMeta{"claude/a": {Trashed: true}, "claude/b": {Pinned: true}}}
	if err := seed.Save(path); err != nil {
		t.Fatal(err)
	}
	c, _ := Load(path)
	delete(c.Meta, "claude/a")
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(path)
	if got.Meta["claude/a"] != nil || got.Meta["claude/b"] == nil {
		t.Errorf("meta after drop: %+v", got.Meta)
	}
}

func TestSecondCorruptionKeepsFirstBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	for _, body := range []string{"{first", "{second"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatal("expected a parse error")
		}
		time.Sleep(2 * time.Millisecond)
	}
	backups, _ := filepath.Glob(path + ".corrupt*")
	if len(backups) != 2 {
		t.Fatalf("want 2 backups, got %v", backups)
	}
}

// Save zeroes times JSON cannot hold, so one bad vendor time cannot fail the whole file.
func TestSaveZeroesTimesJSONCannotHold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	c := empty()
	c.Sessions = []adapter.Session{
		{CLI: "antigravity", ID: "far", CreatedAt: time.Unix(1<<40, 0), LastActiveAt: time.Unix(1790000000, 0)},
	}
	c.Meta["antigravity/far"] = &SessionMeta{Pinned: true}
	if err := c.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 1 || !got.Sessions[0].CreatedAt.IsZero() || got.Sessions[0].LastActiveAt.Unix() != 1790000000 {
		t.Errorf("sessions = %+v, want the bad time zeroed and the good one kept", got.Sessions)
	}
	if m := got.Meta["antigravity/far"]; m == nil || !m.Pinned {
		t.Errorf("pin lost: %+v", m)
	}
}

// A panic in one adapter's scan is that adapter's error; its known entries stay cached.
func TestScanAllRecoversAdapterPanic(t *testing.T) {
	known := []adapter.Session{{CLI: "bad", ID: "kept", SourcePath: "/k"}}
	c := &Cache{Sessions: slices.Clone(known)}
	adapters := []adapter.Adapter{
		panicAdapter{stubAdapter{id: "bad", supported: true}},
		stubAdapter{id: "good", supported: true, sessions: []adapter.Session{{CLI: "good", ID: "g"}}},
	}
	errs := MergeScan(c, ScanAll(context.Background(), adapters, c.KnownByPath()))
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "bad") || !strings.Contains(errs[0].Error(), "parser bug") {
		t.Fatalf("errs = %v, want the panic as bad's error", errs)
	}
	if c.ByKey("bad/kept") == nil || c.ByKey("good/g") == nil {
		t.Errorf("sessions = %+v, want bad's known entry kept and good's scan merged", c.Sessions)
	}
}

func fileStamp(t *testing.T, path string) (time.Time, uint64) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.ModTime(), st.Sys().(*syscall.Stat_t).Ino
}

// A scan that changed nothing must not rewrite the file, which would cost a full fsync.
func TestSaveWithoutChangesLeavesTheFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	c := empty()
	c.Sessions = []adapter.Session{{CLI: "codex", ID: "a", Title: "one", LastActiveAt: time.Unix(1790000000, 0)}}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	mtime, ino := fileStamp(t, path)
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded.Merge("codex", []adapter.Session{{CLI: "codex", ID: "a", Title: "one", LastActiveAt: time.Unix(1790000000, 0)}})
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	if m, i := fileStamp(t, path); !m.Equal(mtime) || i != ino {
		t.Fatalf("unchanged saves rewrote the file: mtime %v → %v, inode %d → %d", mtime, m, ino, i)
	}

	loaded.Meta["codex/a"] = &SessionMeta{Pinned: true}
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, i := fileStamp(t, path); i == ino {
		t.Error("a pin was not written")
	}
	if got, _ := Load(path); got.Meta["codex/a"] == nil || !got.Meta["codex/a"].Pinned {
		t.Errorf("pin lost: %+v", got.Meta)
	}
}

// A file whose stat still matches what this Cache read or wrote is not decoded
// again under the lock. Content changed behind an identical stat proves it.
func TestSaveSkipsTheRereadWhileTheStatMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	c := empty()
	c.Sessions = []adapter.Session{{CLI: "codex", ID: "a", Title: "one", LastActiveAt: time.Unix(1790000000, 0)}}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	data, _ := os.ReadFile(path)
	tampered := strings.Replace(string(data), `"one"`, `"two"`, 1)
	if err := os.WriteFile(path, []byte(tampered), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != tampered {
		t.Error("Save re-read a file whose stat matched what it last wrote")
	}
}

func TestScanCarriesSourceStatesPerCLI(t *testing.T) {
	c := empty()
	c.Sources = map[string]adapter.SourceState{
		"/codex/a": {CLI: "codex", Off: 1},
		"/codex/b": {CLI: "codex", Off: 2},
		"/other/x": {CLI: "other", Off: 3},
	}
	codex := &sourceAdapter{
		stubAdapter: stubAdapter{id: "codex", supported: true, sessions: []adapter.Session{{CLI: "codex", ID: "a"}}},
		put:         map[string]adapter.SourceState{"/codex/a": {Off: 10}},
	}
	other := &sourceAdapter{
		stubAdapter: stubAdapter{id: "other", supported: true},
		put:         map[string]adapter.SourceState{"/other/x": {Off: 30}},
		fail:        errors.New("home unreadable"),
	}
	MergeScan(c, c.Scan(context.Background(), []adapter.Adapter{codex, other}))
	if len(codex.got) != 1 || codex.got["/codex/a"].Off != 1 {
		t.Errorf("codex was given %v, want only its own state for /codex/a", codex.got)
	}
	want := map[string]adapter.SourceState{
		"/codex/a": {CLI: "codex", Off: 10},
		"/other/x": {CLI: "other", Off: 3},
	}
	if !reflect.DeepEqual(c.Sources, want) {
		t.Errorf("sources = %v, want codex's replaced (b no longer scanned) and the failed CLI's kept", c.Sources)
	}

	path := filepath.Join(t.TempDir(), "sessions.json")
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	snap := c.Detach()
	c.Sources["/codex/a"] = adapter.SourceState{CLI: "codex", Off: 99}
	if snap.Sources["/codex/a"].Off != 10 {
		t.Error("Detach shares the sources map")
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got.Sources, want) {
		t.Errorf("loaded sources = %v, %v", got.Sources, err)
	}
}

func TestOldCacheVersionDropsSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	body := `{"version":1,"sessions":[],"sources":{"/a":{"cli":"codex","v":1,"off":5}},"meta":{"codex/a":{"pinned":true}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sources) != 0 || got.Meta["codex/a"] == nil {
		t.Errorf("sources %v, meta %v: want sources dropped with the sessions, meta kept", got.Sources, got.Meta)
	}
}

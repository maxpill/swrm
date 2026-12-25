// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package trash

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("SWRM_HOME", filepath.Join(t.TempDir(), "swrm"))
}

// fakeSession writes a transcript in a directory standing in for a CLI's
// storage and returns the Session describing it.
func fakeSession(t *testing.T, cli, id, body string) adapter.Session {
	t.Helper()
	dir := filepath.Join(t.TempDir(), cli, "projects")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return adapter.Session{
		CLI: cli, ID: id, Title: "a session", Cwd: "/w/x",
		SourcePath: path, LastActiveAt: time.Now(),
	}
}

func TestMoveTakesFileOutOfVendorDirAndRestorePutsItBack(t *testing.T) {
	isolate(t)
	const body = `{"type":"user","message":"hello"}`
	s := fakeSession(t, "claude", "abc", body)

	e, err := Move(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.SourcePath); !os.IsNotExist(err) {
		t.Error("transcript still in the CLI's directory — no disk was reclaimed")
	}
	if e.Bytes != int64(len(body)) {
		t.Errorf("recorded %d bytes, want %d", e.Bytes, len(body))
	}

	if _, err := Restore("claude", "abc"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(s.SourcePath)
	if err != nil {
		t.Fatalf("not restored: %v", err)
	}
	if string(got) != body {
		t.Errorf("content changed on the round trip: %q", got)
	}
	// The graveyard entry is gone once restored.
	all, _ := List()
	if len(all) != 0 {
		t.Errorf("%d entries remain after restore", len(all))
	}
}

// The manifest is what makes a trashed file recoverable, so it must be on
// disk before the file is moved — not after.
func TestMoveWritesManifestBeforeMovingFile(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "codex", "roll-1", "x")
	if _, err := Move(s); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root(), "codex", "roll-1")
	if _, err := os.Stat(manifestPath(dir)); err != nil {
		t.Fatalf("no manifest: %v", err)
	}
	e, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.OriginalPath != s.SourcePath {
		t.Errorf("manifest points at %q, want %q", e.OriginalPath, s.SourcePath)
	}
}

// Restoring must never clobber a file that came back at the original path.
func TestRestoreRefusesToOverwrite(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "abc", "original")
	if _, err := Move(s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SourcePath, []byte("something new"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Restore("claude", "abc"); err == nil {
		t.Fatal("restore overwrote a file that reappeared")
	}
	got, _ := os.ReadFile(s.SourcePath)
	if string(got) != "something new" {
		t.Errorf("the newer file was clobbered: %q", got)
	}
	// And the trashed copy is still recoverable.
	if all, _ := List(); len(all) != 1 {
		t.Error("failed restore lost the trashed entry")
	}
}

func TestListNewestFirst(t *testing.T) {
	isolate(t)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := Move(fakeSession(t, "claude", id, "12345")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	all, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d entries, want 3", len(all))
	}
	if all[0].SessionID != "c" {
		t.Errorf("first entry is %s, want the newest (c)", all[0].SessionID)
	}
}

func TestPurgeOnlyRemovesOldEntries(t *testing.T) {
	isolate(t)
	if _, err := Move(fakeSession(t, "claude", "fresh", "x")); err != nil {
		t.Fatal(err)
	}
	old := fakeSession(t, "claude", "stale", "x")
	if _, err := Move(old); err != nil {
		t.Fatal(err)
	}
	// Backdate the stale entry's manifest.
	dir := filepath.Join(root(), "claude", "stale")
	e, _ := readManifest(dir)
	e.TrashedAt = time.Now().Add(-48 * time.Hour)
	if err := writeManifest(dir, e); err != nil {
		t.Fatal(err)
	}

	all, _ := List()
	var doomed []Entry
	for _, e := range all {
		if time.Since(e.TrashedAt) >= 24*time.Hour {
			doomed = append(doomed, e)
		}
	}
	removed, err := Purge(doomed)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].SessionID != "stale" {
		t.Fatalf("purged %v, want just the stale entry", removed)
	}
	all, _ = List()
	if len(all) != 1 || all[0].SessionID != "fresh" {
		t.Errorf("remaining = %v, want the fresh entry", all)
	}
}

func TestPurgeZeroDurationRemovesEverything(t *testing.T) {
	isolate(t)
	for _, id := range []string{"a", "b"} {
		if _, err := Move(fakeSession(t, "claude", id, "x")); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := List()
	removed, err := Purge(all)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Errorf("purged %d, want 2", len(removed))
	}
	if all, _ := List(); len(all) != 0 {
		t.Errorf("%d entries survived a full purge", len(all))
	}
}

func TestPurgeLeavesEntriesTrashedAfterTheList(t *testing.T) {
	isolate(t)
	if _, err := Move(fakeSession(t, "claude", "seen", "x")); err != nil {
		t.Fatal(err)
	}
	confirmed, _ := List()
	if _, err := Move(fakeSession(t, "claude", "late", "x")); err != nil {
		t.Fatal(err)
	}
	if _, err := Purge(confirmed); err != nil {
		t.Fatal(err)
	}
	all, _ := List()
	if len(all) != 1 || all[0].SessionID != "late" {
		t.Errorf("remaining = %v, want only the entry trashed after confirmation", all)
	}
}

// Cursor's sessions live server-side; there is nothing to move.
func TestMoveRejectsSessionWithNoLocalFile(t *testing.T) {
	isolate(t)
	if _, err := Move(adapter.Session{CLI: "cursor", ID: "x"}); err == nil {
		t.Error("a session with no SourcePath was accepted")
	}
}

func TestMoveRejectsSharedStorage(t *testing.T) {
	isolate(t)
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })
	shared := filepath.Join(t.TempDir(), "opencode.db")
	if err := os.WriteFile(shared, []byte("database"), 0o644); err != nil {
		t.Fatal(err)
	}
	adapter.Register(multiFileAdapter{id: "shared", files: nil})
	_, err := Move(adapter.Session{CLI: "shared", ID: "ses_1", SourcePath: shared})
	if err == nil {
		t.Fatal("shared storage was accepted for trashing")
	}
	if _, statErr := os.Stat(shared); statErr != nil {
		t.Fatalf("shared storage was moved or removed: %v", statErr)
	}
}

// Identifiers become path components.
func TestEntryDirRejectsTraversal(t *testing.T) {
	isolate(t)
	for _, tc := range [][2]string{
		{"claude", "../../etc"}, {"../x", "id"}, {"", "id"}, {"claude", ""},
		{"claude", ".."}, {`a\b`, "id"},
	} {
		if _, err := entryDir(tc[0], tc[1]); err == nil {
			t.Errorf("entryDir(%q, %q) was allowed", tc[0], tc[1])
		}
	}
}

func TestListOnFreshInstallIsEmpty(t *testing.T) {
	isolate(t)
	all, err := List()
	if err != nil || len(all) != 0 {
		t.Errorf("got %d entries, err %v", len(all), err)
	}
}

func TestRestoreUnknownEntry(t *testing.T) {
	isolate(t)
	if _, err := Restore("claude", "nope"); err == nil {
		t.Error("restoring a nonexistent entry succeeded")
	}
}

// multiFileAdapter stands in for a CLI whose storage is spread over several directories.
type multiFileAdapter struct {
	id    string
	files []string
}

func (m multiFileAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: m.id, DisplayName: m.id, Binary: m.id}
}
func (m multiFileAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{}, nil
}
func (m multiFileAdapter) Capabilities() adapter.Capabilities { return adapter.Capabilities{} }
func (m multiFileAdapter) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	return nil, adapter.ErrNotSupported
}
func (m multiFileAdapter) Preview(context.Context, adapter.Session, int) (string, error) {
	return "", adapter.ErrNotSupported
}
func (m multiFileAdapter) Transcript(context.Context, adapter.Session) (string, error) {
	return "", adapter.ErrNotSupported
}
func (m multiFileAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}
func (m multiFileAdapter) ResumeCommand(adapter.Session) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}
func (m multiFileAdapter) ResumeLatestCommand(string) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}
func (m multiFileAdapter) LaunchCommand(string, []string) (process.Spec, error) {
	return process.Spec{Cmd: m.id}, nil
}
func (m multiFileAdapter) InitialPromptArgs(string) ([]string, error) {
	return nil, adapter.ErrNotSupported
}
func (m multiFileAdapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}
func (m multiFileAdapter) Delete(context.Context, adapter.Session) error {
	return adapter.ErrNotSupported
}
func (m multiFileAdapter) SessionFiles(adapter.Session) []string { return m.files }
func (m multiFileAdapter) ConfigTargets() adapter.ConfigTargets  { return adapter.ConfigTargets{} }
func (m multiFileAdapter) Descriptor() adapter.Descriptor        { return adapter.Descriptor{} }

// A session is not always one file. OpenCode spreads one across session/,
// message/ and part/; all of them must move together, or the rest would be orphaned.
func TestMoveTakesEverySessionFileNotJustTheTranscript(t *testing.T) {
	isolate(t)
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })

	root := t.TempDir()
	write := func(rel, body string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sessionFile := write("storage/session/global/ses_x.json", `{"id":"ses_x"}`)
	msgFile := write("storage/message/ses_x/msg_1.json", `{"id":"msg_1"}`)
	partFile := write("storage/part/msg_1/prt_1.json", `{"id":"prt_1","text":"hello"}`)

	adapter.Register(multiFileAdapter{id: "spread", files: []string{sessionFile, msgFile, partFile}})
	sess := adapter.Session{CLI: "spread", ID: "ses_x", SourcePath: sessionFile}

	e, err := Move(sess)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Files) != 3 {
		t.Fatalf("entry records %d files, want 3: %+v", len(e.Files), e.Files)
	}
	for _, p := range []string{sessionFile, msgFile, partFile} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s was left behind in the vendor's storage", p)
		}
	}
	// The reported size must cover everything moved, or the trash listing
	// under-reports what purging would reclaim.
	var want int64
	for _, f := range e.Files {
		want += f.Bytes
	}
	if e.Bytes != want || e.Bytes == 0 {
		t.Errorf("Bytes = %d, want the sum of every file (%d)", e.Bytes, want)
	}

	if _, err := Restore("spread", "ses_x"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{sessionFile, msgFile, partFile} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was not restored: %v", p, err)
		}
	}
}

// Two of a session's files can share a basename across directories. Flattening
// them into one graveyard directory must not let one overwrite the other, or a
// restore puts back the wrong bytes.
func TestMoveKeepsSameNamedFilesApart(t *testing.T) {
	isolate(t)
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })

	root := t.TempDir()
	write := func(rel, body string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("part/msg_1/prt_1.json", "FIRST")
	b := write("part/msg_2/prt_1.json", "SECOND")

	adapter.Register(multiFileAdapter{id: "collide", files: []string{a, b}})
	if _, err := Move(adapter.Session{CLI: "collide", ID: "s1", SourcePath: a}); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore("collide", "s1"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{a: "FIRST", b: "SECOND"} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if string(got) != want {
			t.Errorf("%s restored as %q, want %q — the two files collided", path, got, want)
		}
	}
}

// Entries written before Files existed are user data and must keep working.
func TestRestoreHandlesEntriesWrittenBeforeFileLists(t *testing.T) {
	isolate(t)
	sess := fakeSession(t, "claude", "old-entry", "{}\n")
	e, err := Move(sess)
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite the manifest in the old single-file shape.
	dir, err := entryDir(e.CLI, e.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	legacy := e
	legacy.Files = nil
	if err := os.Rename(filepath.Join(dir, e.Files[0].RelPath), filepath.Join(dir, e.FileName)); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(dir, legacy); err != nil {
		t.Fatal(err)
	}

	if _, err := Restore("claude", "old-entry"); err != nil {
		t.Fatalf("a pre-Files entry could not be restored: %v", err)
	}
	if _, err := os.Stat(sess.SourcePath); err != nil {
		t.Errorf("the transcript was not put back: %v", err)
	}
}

func TestMoveRefusesToClobberAnExistingEntry(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "dup", "first")
	if _, err := Move(s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SourcePath, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Move(s); err == nil {
		t.Fatal("second Move of the same id must not replace the first entry")
	}
	if got, _ := os.ReadFile(s.SourcePath); string(got) != "second" {
		t.Errorf("source lost after refused Move: %q", got)
	}
	if _, err := Restore("claude", "dup"); err == nil {
		t.Fatal("restore should refuse: the source reappeared")
	}
	_ = os.Remove(s.SourcePath)
	if _, err := Restore("claude", "dup"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(s.SourcePath); string(got) != "first" {
		t.Errorf("first entry clobbered: %q", got)
	}
}

func TestMoveRefusesAnEntryDirAnotherMoveClaimed(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "race", "body")
	dir, err := entryDir(s.CLI, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Move(s); err == nil {
		t.Fatal("Move shared a directory another move had claimed")
	}
	if _, err := os.Stat(s.SourcePath); err != nil {
		t.Errorf("source touched by the refused move: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the other move's directory was removed: %v", err)
	}
}

func TestCopyMovePreservesMode(t *testing.T) {
	d := t.TempDir()
	from, to := filepath.Join(d, "a"), filepath.Join(d, "b")
	if err := os.WriteFile(from, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyMove(from, to); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(to); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Error("source not removed")
	}
}

func TestRestoreAfterPartialRestoreFinishesTheRest(t *testing.T) {
	isolate(t)
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })

	root := t.TempDir()
	a := filepath.Join(root, "a", "one.json")
	b := filepath.Join(root, "b", "two.json")
	for _, p := range []string{a, b} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	adapter.Register(multiFileAdapter{id: "partial", files: []string{a, b}})
	e, err := Move(adapter.Session{CLI: "partial", ID: "s1", SourcePath: a})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := entryDir("partial", "s1")
	if err := move(filepath.Join(dir, e.Files[0].RelPath), a); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(b)); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore("partial", "s1"); err != nil {
		t.Fatalf("restore after a partial restore: %v", err)
	}
	if _, err := os.Stat(b); err != nil {
		t.Errorf("remaining file not restored with its parent dir: %v", err)
	}
}

func TestPurgeSkipsAnEntryRetrashedAfterConfirmation(t *testing.T) {
	isolate(t)
	if _, err := Move(fakeSession(t, "claude", "again", "old")); err != nil {
		t.Fatal(err)
	}
	confirmed, _ := List()
	if _, err := Restore("claude", "again"); err != nil {
		t.Fatal(err)
	}
	if _, err := Move(fakeSession(t, "claude", "again", "new")); err != nil {
		t.Fatal(err)
	}
	removed, err := Purge(confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 0 {
		t.Errorf("purged %v, want nothing", removed)
	}
	if all, _ := List(); len(all) != 1 {
		t.Errorf("the re-trashed entry was purged: %v", all)
	}
}

func TestMoveRecoversALeftoverEmptyEntryDir(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "crashed", "body")
	dir, err := entryDir(s.CLI, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := Move(s); err != nil {
		t.Fatalf("a crash leftover blocked trashing: %v", err)
	}
	if _, err := readManifest(dir); err != nil {
		t.Errorf("no manifest after the retry: %v", err)
	}
}

func TestRestoreFilesNeverReplacesATargetThatAppearedAfterTheCheck(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "race", "original")
	if _, err := Move(s); err != nil {
		t.Fatal(err)
	}
	dir, _ := entryDir(s.CLI, s.ID)
	e, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SourcePath, []byte("recreated"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = restoreFiles(dir, e)
	if err == nil || !strings.Contains(err.Error(), "not overwriting") {
		t.Fatalf("err = %v, want a not-overwriting error", err)
	}
	if got, _ := os.ReadFile(s.SourcePath); string(got) != "recreated" {
		t.Errorf("target was replaced: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, e.files()[0].RelPath)); err != nil {
		t.Errorf("the trashed copy was lost: %v", err)
	}
}

func TestCopyFallbackNeverReplacesAnExistingTarget(t *testing.T) {
	d := t.TempDir()
	from, to := filepath.Join(d, "from"), filepath.Join(d, "to")
	if err := os.WriteFile(from, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := copyMoveFlags(from, to, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want ErrExist", err)
	}
	if got, _ := os.ReadFile(to); string(got) != "keep" {
		t.Errorf("target was replaced: %q", got)
	}
	if _, err := os.Stat(from); err != nil {
		t.Errorf("source removed after a refused copy: %v", err)
	}
}

func TestMoveRecoversALeftoverEntryDirWithUnparseableManifest(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "torn", "body")
	dir, _ := entryDir(s.CLI, s.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(dir), []byte(`{"CLI": "cla`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := Move(s); err != nil {
		t.Fatalf("a torn manifest blocked trashing: %v", err)
	}
	if _, err := readManifest(dir); err != nil {
		t.Errorf("no valid manifest after the retry: %v", err)
	}
}

func TestLeftoverDirHoldingATranscriptIsNeverRemoved(t *testing.T) {
	isolate(t)
	s := fakeSession(t, "claude", "keep", "body")
	dir, _ := entryDir(s.CLI, s.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, "0-keep.jsonl")
	if err := os.WriteFile(moved, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(dir), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	if removeLeftover(dir) {
		t.Error("removed a dir that holds a moved transcript")
	}
	if _, err := os.Stat(moved); err != nil {
		t.Errorf("transcript gone: %v", err)
	}
}

// A Claude session owns its <id>/ directory (subagents/, tool-results/); a
// directory cannot be hard-linked, so the no-replace restore must still move it.
func TestRestorePutsBackASessionDirectory(t *testing.T) {
	isolate(t)
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })

	root := t.TempDir()
	transcript := filepath.Join(root, "sid.jsonl")
	sub := filepath.Join(root, "sid", "subagents", "agent-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(sub), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{transcript, sub} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	adapter.Register(multiFileAdapter{id: "withdir", files: []string{transcript, filepath.Join(root, "sid")}})
	if _, err := Move(adapter.Session{CLI: "withdir", ID: "sid", SourcePath: transcript}); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore("withdir", "sid"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sub); err != nil {
		t.Errorf("session directory not restored: %v", err)
	}
}

// A rename that fails for any reason but a device boundary must not turn into
// a copy: copying out of a directory swrm cannot unlink from left the session
// live and a manifest claiming it was trashed.
func TestMoveCopiesOnlyAcrossDevices(t *testing.T) {
	src := t.TempDir()
	from := filepath.Join(src, "s.jsonl")
	if err := os.WriteFile(from, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(src, 0o755) })
	to := filepath.Join(t.TempDir(), "s.jsonl")
	if err := move(from, to); err == nil {
		t.Fatal("move out of a read-only directory succeeded")
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatal("a failed rename was copied")
	}
}

func TestCopyMoveRemovesTheCopyWhenTheSourceStays(t *testing.T) {
	src := t.TempDir()
	from := filepath.Join(src, "s.jsonl")
	if err := os.WriteFile(from, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(src, 0o755) })
	to := filepath.Join(t.TempDir(), "s.jsonl")
	if err := copyMove(from, to); err == nil {
		t.Fatal("copyMove reported success with the source still in place")
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatal("the copy survived next to the live source")
	}
	if _, err := os.Stat(from); err != nil {
		t.Fatal("the source was lost")
	}
}

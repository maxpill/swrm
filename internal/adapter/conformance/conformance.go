// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package conformance is a shared test suite every adapter must pass.
package conformance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Run asserts capability/behavior consistency for an adapter. Call it from
// each adapter package's tests with a fixture-backed instance.
func Run(t *testing.T, a adapter.Adapter) {
	t.Helper()
	ctx := context.Background()

	info := a.Info()
	if info.ID == "" || info.DisplayName == "" || info.Binary == "" {
		t.Fatalf("Info() has empty fields: %+v", info)
	}

	caps := a.Capabilities()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if caps.LocalSessionEnumeration {
		if err != nil {
			t.Fatalf("ListSessions failed despite LocalSessionEnumeration: %v", err)
		}
		for _, s := range sessions {
			if s.CLI != info.ID {
				t.Errorf("session %s has CLI %q, want %q", s.ID, s.CLI, info.ID)
			}
			if s.ID == "" {
				t.Error("session with empty ID")
			}
			if caps.ResumeByID {
				spec, err := a.ResumeCommand(s)
				if err != nil {
					t.Errorf("ResumeCommand(%s): %v", s.ID, err)
				} else if spec.Cmd == "" {
					t.Errorf("ResumeCommand(%s): empty Cmd", s.ID)
				}
			}
		}
	} else if !errors.Is(err, adapter.ErrNotSupported) {
		t.Fatalf("ListSessions must return ErrNotSupported without enumeration, got %v", err)
	}

	if caps.ResumeLatest {
		spec, err := a.ResumeLatestCommand("/tmp")
		if err != nil && !errors.Is(err, adapter.ErrNotSupported) {
			t.Errorf("ResumeLatestCommand: %v", err)
		}
		if err == nil && spec.Cmd == "" {
			t.Error("ResumeLatestCommand: empty Cmd")
		}
	}

	spec, err := a.LaunchCommand("/tmp", []string{"--help"})
	if err != nil {
		t.Fatalf("LaunchCommand: %v", err)
	}
	if spec.Cmd == "" {
		t.Fatal("LaunchCommand: empty Cmd")
	}

	checkTranscript(t, a, sessions)
	checkMessages(t, a, sessions)
	checkSessionFiles(t, a, sessions)
	checkLive(t, a, sessions)

	// Before checkFork, which writes: a fork is a new session, and re-listing
	// afterwards would find more sessions than this slice describes.
	if caps.IncrementalScan {
		if !caps.LocalSessionEnumeration {
			t.Error("IncrementalScan without LocalSessionEnumeration is meaningless")
		}
		checkIncrementalScan(t, a, sessions)
	}
	if caps.ResumableScan {
		if !caps.LocalSessionEnumeration {
			t.Error("ResumableScan without LocalSessionEnumeration is meaningless")
		}
		checkResumableScan(t, a, sessions)
	}

	if caps.LocalSessionEnumeration {
		checkCanceledScan(t, a)
	}

	checkFork(t, a, sessions)
	checkDelete(t, a, sessions)
	checkSeed(t, a, sessions)
}

// checkLive asserts a LiveProber names sessions the way ListSessions does and
// writes nothing: it reads files a running CLI is writing.
func checkLive(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	p, ok := a.(adapter.LiveProber)
	if !ok {
		return
	}
	var files []string
	known := map[string]bool{}
	for _, s := range sessions {
		known[s.ID] = true
		files = append(files, a.SessionFiles(s)...)
	}
	before, count := hashFiles(t, files), countFiles(t, a, sessions)
	running, err := p.Live(context.Background(), []adapter.Process{{PID: 1, Start: time.Now(), Command: a.Info().Binary}})
	if err != nil {
		t.Errorf("Live: %v", err)
	}
	for _, s := range running {
		if s.CLI != a.Info().ID || !known[s.ID] {
			t.Errorf("Live reported %s/%s, which ListSessions does not list", s.CLI, s.ID)
		}
	}
	if !maps.Equal(before, hashFiles(t, files)) || count != countFiles(t, a, sessions) {
		t.Error("Live changed the CLI's files")
	}
}

// checkCanceledScan: callers replace a CLI's whole cached set with the scan
// result, so a canceled scan must report the cancellation rather than hand back
// a short list that reads as complete.
func checkCanceledScan(t *testing.T, a adapter.Adapter) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("ListSessions with a canceled context returned %d sessions, err %v; want context.Canceled", len(sessions), err)
	}
}

// checkIncrementalScan proves the adapter honors ListOpts.Known instead of
// re-parsing every file. A cached entry is poisoned with a sentinel title: if
// it comes back, the file was reused; if the real title comes back, the
// adapter ignored the cache and the whole incremental scan is dead weight.
func checkIncrementalScan(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	const sentinel = "SENTINEL — served from cache"

	known := map[string]adapter.Session{}
	for _, s := range sessions {
		if s.SourcePath == "" || s.Fingerprint == "" {
			continue
		}
		poisoned := s
		poisoned.Title = sentinel
		// Branch, Model and MessageCount are poisoned too. A scanner that
		// re-derived them while honouring Known for the title would pay the
		// read it claims to skip, and would report values that disagree with
		// the cache it just served.
		poisoned.Branch = sentinel
		poisoned.Model = sentinel
		poisoned.MessageCount = -1
		known[s.SourcePath] = poisoned
	}
	if len(known) == 0 {
		return // nothing is known yet, so there is no cached entry to reuse.
	}

	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	if err != nil {
		t.Fatalf("ListSessions with Known: %v", err)
	}
	if len(got) != len(sessions) {
		t.Fatalf("incremental scan returned %d sessions, want %d", len(got), len(sessions))
	}
	for _, s := range got {
		if known[s.SourcePath].SourcePath == "" {
			continue
		}
		if s.Title != sentinel {
			t.Errorf("session %s re-parsed despite matching fingerprint (title %q)", s.ID, s.Title)
		}
		for _, f := range []struct{ name, got string }{
			{"Branch", s.Branch},
			{"Model", s.Model},
		} {
			if f.got != sentinel {
				t.Errorf("session %s: %s came back as %q rather than the cached value — "+
					"the field is re-derived even when the fingerprint matches",
					s.ID, f.name, f.got)
			}
		}
		if s.MessageCount != -1 {
			t.Errorf("session %s: MessageCount came back as %d rather than the cached value",
				s.ID, s.MessageCount)
		}
	}
}

// sentinelCount is added to every number of a poisoned fold: a session whose
// count shows it was resumed from the poisoned state.
const sentinelCount = 1000

// checkResumableScan proves a resumed scan is a full scan, only cheaper. Each
// session file is cut at every line boundary and once mid-line: the prefix is
// scanned, the rest appended, and the rescan from the prefix's states must
// equal a scan from nothing, byte for byte. A poisoned state then proves the
// resume path runs on an appended file, and is never trusted for a file
// rewritten in place, truncated or replaced.
func checkResumableScan(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	files := map[string]bool{}
	for _, s := range sessions {
		if st, err := os.Stat(s.SourcePath); err == nil && st.Mode().IsRegular() {
			files[s.SourcePath] = true
		}
	}
	for path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		// Others checks read this fixture after: restore its bytes and its time.
		defer func() {
			writeInPlace(t, path, data)
			if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
				t.Fatal(err)
			}
		}()
		cuts := []int{0}
		for i, b := range data {
			if b == '\n' && i+1 < len(data) {
				cuts = append(cuts, i+1)
			}
		}
		last := cuts[len(cuts)-1]
		cuts = append(cuts, last+(len(data)-last)/2)
		for _, cut := range cuts {
			writeInPlace(t, path, data[:cut])
			_, prior := resumableList(t, a, nil)
			writeInPlace(t, path, data)
			resumed, _ := resumableList(t, a, prior)
			full, _ := resumableList(t, a, nil)
			if resumed != full {
				t.Fatalf("%s cut at byte %d: resumed scan differs from a full one\nresumed %s\nfull    %s",
					filepath.Base(path), cut, resumed, full)
			}
		}

		_, prior := resumableList(t, a, nil)
		if _, ok := prior[path]; !ok {
			t.Fatalf("%s: scan left no state to resume from", filepath.Base(path))
		}
		poisoned := poison(t, prior, path)
		end := data[:len(data)-1]
		lastLine := data[bytes.LastIndexByte(end, '\n')+1:]
		writeInPlace(t, path, append(slices.Clone(data), lastLine...))
		if got, _ := resumableList(t, a, poisoned); !hasCountAbove(t, got, sentinelCount) {
			t.Errorf("%s: an appended file ignored its stored state — resume never ran: %s", filepath.Base(path), got)
		}

		changed := slices.Clone(data)
		changed[0] ^= 0x20
		for _, m := range []struct {
			name  string
			write func()
		}{
			{"rewritten in place", func() { writeInPlace(t, path, changed) }},
			{"truncated", func() { writeInPlace(t, path, data[:len(data)/2]) }},
			{"replaced", func() { replace(t, path, data) }},
		} {
			writeInPlace(t, path, data)
			_, prior := resumableList(t, a, nil)
			m.write()
			got, _ := resumableList(t, a, poison(t, prior, path))
			full, _ := resumableList(t, a, nil)
			if got != full {
				t.Errorf("%s %s: the stored state was trusted\ngot  %s\nfull %s", filepath.Base(path), m.name, got, full)
			}
		}
	}
}

// resumableList lists with prior as the last scan's states, lowered to keep a
// state for every file, and returns the sessions as JSON and the new states.
func resumableList(t *testing.T, a adapter.Adapter, prior map[string]adapter.SourceState) (string, map[string]adapter.SourceState) {
	t.Helper()
	src := adapter.NewSources(prior)
	src.Min = 0
	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Sources: src})
	if err != nil {
		t.Fatalf("ListSessions with Sources: %v", err)
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), src.States()
}

// poison adds sentinelCount to every number of path's fold.
func poison(t *testing.T, states map[string]adapter.SourceState, path string) map[string]adapter.SourceState {
	t.Helper()
	out := maps.Clone(states)
	if st, ok := states[path]; ok {
		var fold map[string]any
		if err := json.Unmarshal(st.Fold, &fold); err != nil {
			t.Fatalf("a ResumableScan fold must be a JSON object: %v", err)
		}
		for k, v := range fold {
			if n, ok := v.(float64); ok {
				fold[k] = n + sentinelCount
			}
		}
		raw, err := json.Marshal(fold)
		if err != nil {
			t.Fatal(err)
		}
		st.Fold = raw
		out[path] = st
	}
	return out
}

func hasCountAbove(t *testing.T, listed string, n int) bool {
	t.Helper()
	var got []adapter.Session
	if err := json.Unmarshal([]byte(listed), &got); err != nil {
		t.Fatal(err)
	}
	for _, s := range got {
		if s.MessageCount >= n {
			return true
		}
	}
	return false
}

// writeInPlace rewrites path through its own inode, as an appending writer
// or an in-place rewrite would.
func writeInPlace(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// replace swaps path for a new file holding data, as an atomic save would.
func replace(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// checkTranscript asserts the Transcript/IndexableTranscript contract: the
// capability and the method must agree, or the search index silently covers
// less than it claims.
func checkTranscript(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	caps := a.Capabilities()

	if !caps.IndexableTranscript {
		_, err := a.Transcript(context.Background(), adapter.Session{})
		if !errors.Is(err, adapter.ErrNotSupported) {
			t.Errorf("Transcript must return ErrNotSupported without IndexableTranscript, got %v", err)
		}
		return
	}
	if len(sessions) == 0 {
		return
	}

	full, err := a.Transcript(context.Background(), sessions[0])
	if err != nil {
		t.Fatalf("Transcript: %v", err)
	}
	// Transcript must not truncate the way Preview does — that difference is
	// the whole reason it exists. Only comparable when the fixture has
	// enough on disk for Preview to render at all.
	if preview, err := a.Preview(context.Background(), sessions[0], 2); err == nil && preview != "" && full == "" {
		t.Error("Transcript is empty for a session Preview can render")
	}
}

// checkMessages asserts the Messages/StructuredTranscript contract, the same
// way checkTranscript does: capability and method must agree, and a session
// Preview can render must yield speaker-attributed turns.
func checkMessages(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	caps := a.Capabilities()

	if !caps.StructuredTranscript {
		_, err := a.Messages(context.Background(), adapter.Session{})
		if !errors.Is(err, adapter.ErrNotSupported) {
			t.Errorf("Messages must return ErrNotSupported without StructuredTranscript, got %v", err)
		}
		return
	}
	if len(sessions) == 0 {
		return
	}

	msgs, err := a.Messages(context.Background(), sessions[0])
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if preview, err := a.Preview(context.Background(), sessions[0], 2); err == nil && preview != "" && len(msgs) == 0 {
		t.Error("Messages is empty for a session Preview can render")
	}
	for i, m := range msgs {
		if m.Speaker == "" {
			t.Errorf("message %d has no speaker", i)
		}
		if m.Text == "" {
			t.Errorf("message %d has no text", i)
		}
		for j, tc := range m.Tools {
			if tc.Name == "" {
				t.Errorf("message %d tool call %d has no name", i, j)
			}
		}
	}
	checkAnchors(t, msgs)
	for _, s := range sessions {
		if s.MessageCount <= 0 {
			continue
		}
		got, err := a.Messages(context.Background(), s)
		if err == nil && len(got) != s.MessageCount {
			t.Errorf("session %s: MessageCount %d but Messages returned %d", s.ID, s.MessageCount, len(got))
		}
	}
}

// checkAnchors asserts every turn can be addressed. An anchor identifies the
// source record a turn came from, and callers use it to point back at a
// specific turn — a blank one is unaddressable and a duplicate is ambiguous,
// so both make anchors useless for the adapter that ships them.
func checkAnchors(t *testing.T, msgs []adapter.Message) {
	t.Helper()
	seen := make(map[string]int, len(msgs))
	for i, m := range msgs {
		if m.Anchor == "" {
			t.Errorf("message %d has no anchor", i)
			continue
		}
		if prev, dup := seen[m.Anchor]; dup {
			t.Errorf("messages %d and %d share anchor %q", prev, i, m.Anchor)
			continue
		}
		seen[m.Anchor] = i
	}
}

// checkSessionFiles asserts the file list is usable by trash: every path must
// exist and be absolute, because trash joins them into its own directory and a
// relative or invented path is how a move lands somewhere nobody meant.
func checkSessionFiles(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	for _, s := range sessions {
		files := a.SessionFiles(s)
		if s.SourcePath == "" {
			if len(files) > 0 {
				t.Errorf("session %s has no SourcePath but claims files %v", s.ID, files)
			}
			continue
		}
		if len(files) == 0 {
			t.Errorf("session %s has a SourcePath but SessionFiles is empty — trash would move nothing", s.ID)
			continue
		}
		var hasSource bool
		for _, p := range files {
			if !filepath.IsAbs(p) {
				t.Errorf("session %s: SessionFiles returned a relative path %q", s.ID, p)
			}
			if _, err := os.Stat(p); err != nil {
				t.Errorf("session %s: SessionFiles lists %q, which does not exist: %v", s.ID, p, err)
			}
			if p == s.SourcePath {
				hasSource = true
			}
		}
		if !hasSource {
			t.Errorf("session %s: SessionFiles omits the transcript at %s", s.ID, s.SourcePath)
		}
	}
}

// checkFork asserts the Fork/Capabilities contract, and that forking is
// non-destructive. The before/after hashes are the important part: an
// implementation that truncated in place would pass every other assertion here
// while destroying the session it was asked to branch from.
func checkFork(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	ctx := context.Background()
	caps := a.Capabilities()

	if !caps.Fork {
		if _, err := a.Fork(ctx, adapter.Session{}, "anchor"); !errors.Is(err, adapter.ErrNotSupported) {
			t.Errorf("Fork must return ErrNotSupported without the Fork capability, got %v", err)
		}
		return
	}
	if !caps.StructuredTranscript {
		t.Error("Fork without StructuredTranscript is unusable: anchors come from Messages")
		return
	}
	if len(sessions) == 0 {
		return
	}
	orig := sessions[0]
	msgs, err := a.Messages(ctx, orig)
	if err != nil || len(msgs) == 0 {
		return // nothing anchored to fork from
	}

	before := hashFiles(t, a.SessionFiles(orig))

	// A bogus anchor must be refused outright. A partial write is worse than a
	// refusal, so the file count must not move either.
	countBefore := countFiles(t, a, sessions)
	if _, err := a.Fork(ctx, orig, "definitely-not-an-anchor"); err == nil {
		t.Error("Fork accepted an anchor that matches no message")
	}
	if got := countFiles(t, a, sessions); got != countBefore {
		t.Errorf("a refused fork changed the file count from %d to %d", countBefore, got)
	}

	fork, err := a.Fork(ctx, orig, msgs[len(msgs)-1].Anchor)
	if err != nil {
		t.Fatalf("Fork at the last anchor: %v", err)
	}
	if fork.ID == "" || fork.ID == orig.ID {
		t.Errorf("fork ID = %q, want a new one (original %q)", fork.ID, orig.ID)
	}
	if fork.CLI != a.Info().ID {
		t.Errorf("fork CLI = %q, want %q", fork.CLI, a.Info().ID)
	}
	if fork.SourcePath == orig.SourcePath {
		t.Error("the fork shares the original's file")
	}
	if caps.ResumeByID {
		if spec, err := a.ResumeCommand(fork); err != nil || spec.Cmd == "" {
			t.Errorf("the fork is not resumable: %v %+v", err, spec)
		}
	}

	// This is the check that matters: the original is untouched.
	for path, sum := range before {
		if now := hashFile(t, path); now != sum {
			t.Errorf("forking modified the original's file %s", path)
		}
	}

	// Forking at the last turn preserves the whole conversation.
	forkMsgs, err := a.Messages(ctx, fork)
	if err != nil {
		t.Fatalf("Messages(fork): %v", err)
	}
	if len(forkMsgs) != len(msgs) {
		t.Errorf("fork at the last anchor has %d messages, want %d", len(forkMsgs), len(msgs))
	}
	for i := range forkMsgs {
		if i < len(msgs) && forkMsgs[i].Text != msgs[i].Text {
			t.Errorf("fork message %d differs from the original", i)
			break
		}
	}

	// Forking mid-conversation drops what follows and keeps the prefix exactly.
	if len(msgs) >= 2 {
		mid := len(msgs) / 2
		part, err := a.Fork(ctx, orig, msgs[mid].Anchor)
		if err != nil {
			t.Fatalf("Fork at a middle anchor: %v", err)
		}
		partMsgs, err := a.Messages(ctx, part)
		if err != nil {
			t.Fatalf("Messages(mid fork): %v", err)
		}
		if len(partMsgs) != mid+1 {
			t.Errorf("mid fork kept %d messages, want exactly %d", len(partMsgs), mid+1)
		}
		if len(partMsgs) == 0 {
			t.Error("mid fork kept nothing")
		}
		for i := range partMsgs {
			if partMsgs[i].Text != msgs[i].Text {
				t.Errorf("mid fork message %d does not match the original prefix", i)
				break
			}
		}
	}
}

// checkDelete asserts only the capability contract. Actually running it would
// ask a vendor CLI to mutate state, which the e2e suite does against a fake
// binary instead.
func checkDelete(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	if a.Capabilities().Delete {
		return
	}
	if err := a.Delete(context.Background(), adapter.Session{}); !errors.Is(err, adapter.ErrNotSupported) {
		t.Errorf("Delete must return ErrNotSupported without the Delete capability, got %v", err)
	}
}

func hashFiles(t *testing.T, paths []string) map[string]string {
	t.Helper()
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		out[p] = hashFile(t, p)
	}
	return out
}

func hashFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return "missing:" + err.Error()
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// countFiles counts everything under the directories the adapter's sessions
// live in, so a stray write anywhere near them is visible.
func countFiles(t *testing.T, a adapter.Adapter, sessions []adapter.Session) int {
	t.Helper()
	roots := map[string]bool{}
	for _, s := range sessions {
		for _, p := range a.SessionFiles(s) {
			roots[filepath.Dir(p)] = true
		}
	}
	n := 0
	for root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		n += len(entries)
	}
	return n
}

// checkSeed asserts a Seeder writes a session its own adapter reads back turn
// for turn, under the original's title, without touching anything that was
// already there — and that Unseed takes it away again.
func checkSeed(t *testing.T, a adapter.Adapter, sessions []adapter.Session) {
	t.Helper()
	sd, ok := a.(adapter.Seeder)
	if !ok {
		return
	}
	ctx := context.Background()
	const title = "fix the flaky e2e test"
	req := adapter.SeedRequest{
		Cwd:   t.TempDir(),
		Title: title,
		Turns: []adapter.SeedTurn{
			{User: true, Text: adapter.HandoffPrefix + "Other CLI: " + title + "\nThis conversation started elsewhere."},
			{Text: "I'll look at the test first."},
			{User: true, Text: "Pick a codename."},
			{Text: "[tool Bash] ls\n[output]\nREADME.md\n[/output]\nThe codename is HELIOTROPE."},
		},
		Now: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC),
	}
	if sd.SeedVerifiedThrough() == "" {
		t.Error("SeedVerifiedThrough is empty: name the CLI version the seed was resumed on")
	}
	before := map[string]string{}
	for _, s := range sessions {
		for p, sum := range hashFiles(t, a.SessionFiles(s)) {
			before[p] = sum
		}
	}

	s, err := sd.Seed(ctx, req)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if s.ID == "" || s.CLI != a.Info().ID {
		t.Fatalf("seeded session = %+v", s)
	}
	msgs, err := a.Messages(ctx, s)
	if err != nil {
		t.Fatalf("Messages(seeded): %v", err)
	}
	if len(msgs) != len(req.Turns) {
		t.Fatalf("seeded session reads back %d turns, want %d: %+v", len(msgs), len(req.Turns), msgs)
	}
	for i, m := range msgs {
		want := req.Turns[i]
		if (m.Speaker == "You") != want.User || strings.TrimSpace(m.Text) != strings.TrimSpace(want.Text) {
			t.Errorf("turn %d = %s %q, want user=%v %q", i, m.Speaker, m.Text, want.User, want.Text)
		}
	}
	if spec, err := a.ResumeCommand(s); err != nil || spec.Cmd == "" {
		t.Errorf("the seeded session is not resumable: %v %+v", err, spec)
	}
	listed, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil {
		t.Fatalf("ListSessions after Seed: %v", err)
	}
	found := false
	for _, l := range listed {
		if l.ID == s.ID {
			found = true
			if l.Title != title {
				t.Errorf("seeded session listed as %q, want the original's title %q", l.Title, title)
			}
		}
	}
	if !found {
		t.Errorf("seeded session %s is not listed", s.ID)
	}

	again, err := sd.Seed(ctx, req)
	if err != nil || again.ID == s.ID {
		t.Errorf("a second Seed = %q, %v; want a new session", again.ID, err)
	}
	for p, sum := range before {
		if now := hashFile(t, p); now != sum {
			t.Errorf("seeding modified an existing file %s", p)
		}
	}

	if pr, ok := a.(adapter.ShapeProber); ok {
		ours, err := pr.ShapeOf(s.SourcePath)
		if err != nil || len(ours) == 0 {
			t.Errorf("ShapeOf(seeded) = %v, %v", ours, err)
		}
		if ref, ok := pr.ReferenceSession(nil, s.SourcePath); ok {
			if ref == s.SourcePath || ref == again.SourcePath {
				t.Errorf("ReferenceSession returned a seeded file %s", ref)
			}
			vendor, err := pr.ShapeOf(ref)
			if err != nil {
				t.Errorf("ShapeOf(%s): %v", ref, err)
			}
			if drift := adapter.ShapeDrift(ours, vendor); len(drift) > 0 {
				t.Errorf("the seed writes keys the fixture's vendor file lacks: %v", drift)
			}
		}
	}

	for _, x := range []adapter.Session{s, again} {
		if err := sd.Unseed(ctx, x, nil); err != nil {
			t.Errorf("Unseed(%s): %v", x.ID, err)
		}
	}
	after, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil {
		t.Fatalf("ListSessions after Unseed: %v", err)
	}
	for _, l := range after {
		if l.ID == s.ID || l.ID == again.ID {
			t.Errorf("Unseed left %s listed", l.ID)
		}
	}
}

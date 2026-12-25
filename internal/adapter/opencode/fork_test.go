// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestForkMintsANewSessionAndLeavesTheOriginalAlone(t *testing.T) {
	a := fixtureAdapter(t)
	ctx := context.Background()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("scan: %v, %d sessions", err, len(sessions))
	}
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	raw, _ := os.ReadFile(sessions[0].SourcePath)
	raw = []byte(strings.Replace(string(raw), "/Users/test/proj", proj, 1))
	if err := os.WriteFile(sessions[0].SourcePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	sessions, err = a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("rescan: %v, %d sessions", err, len(sessions))
	}
	orig := sessions[0]
	before, err := os.ReadFile(orig.SourcePath)
	if err != nil {
		t.Fatal(err)
	}

	fork, err := a.Fork(ctx, orig, "msg_asst1")
	if err != nil {
		t.Fatal(err)
	}
	if fork.ID == orig.ID {
		t.Fatalf("fork reused the original id %s", fork.ID)
	}
	after, _ := os.ReadFile(orig.SourcePath)
	if string(before) != string(after) {
		t.Errorf("fork rewrote the original session:\n%s\n->\n%s", before, after)
	}
	if fork.Cwd != orig.Cwd {
		t.Errorf("fork cwd = %q, want the original's %q", fork.Cwd, orig.Cwd)
	}

	msgs, err := a.Messages(ctx, fork)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("fork messages = %d, %v", len(msgs), err)
	}
	for _, m := range msgs {
		if m.Anchor == "msg_asst1" || m.Anchor == "msg_user1" {
			t.Errorf("fork kept message id %s", m.Anchor)
		}
	}
	if !strings.HasPrefix(fork.ID, "ses_") {
		t.Errorf("fork id %q", fork.ID)
	}
}

func TestSeedMetadataAndCommands(t *testing.T) {
	a := fixtureAdapter(t)
	if v := a.SeedVerifiedThrough(); v != "1.18.32" {
		t.Errorf("SeedVerifiedThrough = %q", v)
	}
	if _, err := a.ForkCommand(adapter.Session{ID: "ses_x", Account: "work"}); err == nil {
		t.Error("ForkCommand allowed a profile session")
	}
	spec, err := a.ForkCommand(adapter.Session{ID: "ses_x", Cwd: "/w"})
	if err != nil || strings.Join(spec.Args, " ") != "--session ses_x --fork" || spec.Dir != "/w" {
		t.Errorf("ForkCommand = %+v, %v", spec, err)
	}
	if h, _ := a.HeadlessCommand("/w"); strings.Join(h.Args, " ") != "run" || h.Dir != "/w" {
		t.Errorf("HeadlessCommand = %+v", h)
	}
}

func TestNewIDShape(t *testing.T) {
	a, b := newID("msg", false), newID("msg", false)
	if len(a) != len("msg_")+26 || a >= b {
		t.Errorf("ids %q %q: wrong length or not ascending", a, b)
	}
	s1, s2 := newID("ses", true), newID("ses", true)
	if s1 <= s2 {
		t.Errorf("session ids %q %q not descending", s1, s2)
	}
}

func TestMajorVersion(t *testing.T) {
	for in, want := range map[string]int{"2.5.1": 2, "v2.5.1": 2, "opencode v2.5.1": 2, "1.19.6\n": 1, "": 0, "dev": 0} {
		if got := majorVersion(in); got != want {
			t.Errorf("majorVersion(%q) = %d, want %d", in, got, want)
		}
	}
}

// OpenCode 2 moved export/import under `session` and scoped export to the
// cwd's project; the 1.x verbs open its TUI instead.
func TestForkAndSeedThroughOpenCode2(t *testing.T) {
	a := fixtureAdapter(t)
	t.Setenv("SWRM_FAKE_OPENCODE_VERSION", "2.5.1")
	ctx := context.Background()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("scan: %v, %d sessions", err, len(sessions))
	}
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	raw, _ := os.ReadFile(sessions[0].SourcePath)
	if err := os.WriteFile(sessions[0].SourcePath, []byte(strings.Replace(string(raw), "/Users/test/proj", proj, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	sessions, _ = a.ListSessions(ctx, adapter.ListOpts{})
	orig := sessions[0]

	fork, err := a.Fork(ctx, orig, "msg_asst1")
	if err != nil {
		t.Fatal(err)
	}
	if fork.ID == orig.ID || fork.Cwd != orig.Cwd {
		t.Errorf("fork = %+v, want a new session in %s", fork, orig.Cwd)
	}
	if msgs, err := a.Messages(ctx, fork); err != nil || len(msgs) != 2 {
		t.Errorf("fork messages = %d, %v", len(msgs), err)
	}

	if _, err := a.ForkCommand(adapter.Session{ID: "ses_x", Cwd: "/w"}); err == nil {
		t.Error("ForkCommand returned the root --fork that 2.x removed")
	}
	// A headless summary stays out of session lists and in the target's data home.
	if h, _ := a.HeadlessCommand("/w"); strings.Join(h.Args, " ") != "run --standalone --archived" {
		t.Errorf("HeadlessCommand on 2.x = %q", h.Args)
	}

	seeded, err := a.Seed(ctx, adapter.SeedRequest{Cwd: proj, Title: "Handoff from claude: x", Version: "opencode v2.5.1",
		Turns: []adapter.SeedTurn{{User: true, Text: "Handoff from claude: x\n\nremember PELICAN"}, {Text: "PELICAN noted"}}})
	if err != nil {
		t.Fatal(err)
	}
	if msgs, err := a.Messages(ctx, seeded); err != nil || len(msgs) != 2 || !strings.Contains(msgs[1].Text, "PELICAN") {
		t.Errorf("seeded messages = %+v, %v", msgs, err)
	}
	if err := a.Unseed(ctx, seeded, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRemintExportRejectsAMalformedDocument(t *testing.T) {
	for _, doc := range []string{
		`{"info":{"id":"s"},"messages":[{"parts":[]}]}`,
		`{"info":{"id":"s"},"messages":[{"info":{"id":"m"},"parts":["x"]}]}`,
	} {
		if _, err := remintExport([]byte(doc)); err == nil {
			t.Errorf("%s: no error", doc)
		}
	}
	if _, err := remintExportV2([]byte(`{"info":{"id":"s"},"messages":["x"]}`)); err == nil {
		t.Error("v2: no error for a non-object message")
	}
}

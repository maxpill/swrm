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
	"github.com/maxpill/swrm/internal/variant"
)

func profile(t *testing.T) *variant.Variant {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "opencode", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	return p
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

// legacyProfileSession writes one legacy session with a message and a part
// under dataDir.
func legacyProfileSession(t *testing.T, dataDir string) {
	t.Helper()
	writeFile(t, filepath.Join(dataDir, "storage", "session", "global", "ses_prof.json"),
		`{"id":"ses_prof","directory":"/w","title":"Profile chat","time":{"created":1,"updated":2}}`)
	writeFile(t, filepath.Join(dataDir, "storage", "message", "ses_prof", "msg_prof.json"),
		`{"id":"msg_prof","role":"user","time":{"created":5}}`)
	writeFile(t, filepath.Join(dataDir, "storage", "part", "msg_prof", "prt_1.json"),
		`{"type":"text","text":"hello from the profile"}`)
}

func TestLegacyProfileSessionIsReadFromItsOwnHome(t *testing.T) {
	p := profile(t)
	a := &Adapter{DataDir: t.TempDir()}
	legacyProfileSession(t, filepath.Join(p.Home, "opencode"))

	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Account != "work" {
		t.Fatalf("sessions = %+v, want one with Account work", sessions)
	}
	s := sessions[0]

	msgs, err := a.Messages(context.Background(), s)
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Text, "hello from the profile") {
		t.Fatalf("Messages = %+v, %v — read from the default home instead of the profile's", msgs, err)
	}
	files := a.SessionFiles(s)
	if len(files) != 3 {
		t.Errorf("SessionFiles = %v, want session, message and part files", files)
	}
}

func TestDatabaseProfileSessionRecordsItsAccount(t *testing.T) {
	p := profile(t)
	src := databaseFixture(t)
	data, err := os.ReadFile(filepath.Join(src.DataDir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.Home, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Home, "opencode", "opencode.db"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	sessions, err := (&Adapter{DataDir: t.TempDir()}).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) == 0 {
		t.Fatalf("sessions = %d, %v", len(sessions), err)
	}
	for _, s := range sessions {
		if s.Account != "work" {
			t.Errorf("%s Account = %q, want work", s.ID, s.Account)
		}
	}
}

func TestLegacySessionWithNoTitleAndNoPromptIsDropped(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	a := &Adapter{DataDir: t.TempDir()}
	writeFile(t, filepath.Join(a.DataDir, "storage", "session", "global", "ses_empty.json"),
		`{"id":"ses_empty","slug":"calm-sky","title":"New session - 2026-08-12T10:00:00.000Z","time":{"created":1,"updated":2}}`)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Errorf("listed %+v, want none", sessions)
	}
}

func TestForkRunsOpencodeInTheSessionsProfile(t *testing.T) {
	p := profile(t)
	a := &Adapter{DataDir: t.TempDir()}
	legacyProfileSession(t, filepath.Join(p.Home, "opencode"))

	// The stand-in serves whichever data home XDG_DATA_HOME names, which is how
	// account.ResumeEnv points the real binary at a profile.
	fake, err := filepath.Abs("testdata/fake-opencode")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "opencode")
	writeFile(t, wrapper, "#!/bin/sh\nSWRM_FAKE_OPENCODE_DATA=\"$XDG_DATA_HOME/opencode\" exec "+fake+" \"$@\"\n")
	if err := os.Chmod(wrapper, 0o755); err != nil {
		t.Fatal(err)
	}
	a.Bin = wrapper

	ctx := context.Background()
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("scan: %v, %d sessions", err, len(sessions))
	}
	fork, err := a.Fork(ctx, sessions[0], "msg_prof")
	if err != nil {
		t.Fatal(err)
	}
	if fork.Account != "work" || !strings.HasPrefix(fork.SourcePath, filepath.Join(p.Home, "opencode")) {
		t.Errorf("fork = %+v, want a session in the profile home %s", fork, p.Home)
	}
}

func TestInheritedProfileDataHomeSessionsRecordTheirAccount(t *testing.T) {
	p := profile(t)
	legacyProfileSession(t, filepath.Join(p.Home, "opencode"))
	t.Setenv("XDG_DATA_HOME", p.Home)
	sessions, err := New().ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Account != "work" {
		t.Fatalf("sessions = %+v, want one with Account work", sessions)
	}
}

func recordingOpencode(t *testing.T) (bin, seen string) {
	t.Helper()
	dir := t.TempDir()
	seen = filepath.Join(dir, "home")
	bin = filepath.Join(dir, "opencode")
	writeFile(t, bin, "#!/bin/sh\n[ \"$1\" = --version ] && echo 1.19.6 && exit 0\nprintf %s \"$XDG_DATA_HOME\" > "+seen+"\n")
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, seen
}

func TestDeleteRunsInTheSessionsProfileHome(t *testing.T) {
	p := profile(t)
	bin, seen := recordingOpencode(t)
	a := &Adapter{DataDir: t.TempDir(), Bin: bin}
	if err := a.Delete(context.Background(), adapter.Session{CLI: "opencode", ID: "ses_x", Account: "work"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(seen); string(got) != p.Home {
		t.Fatalf("delete ran with XDG_DATA_HOME=%q, want %q", got, p.Home)
	}
}

// A session in the default home must not be exported from an unrelated
// XDG_DATA_HOME the shell happens to carry.
func TestForkExportsFromTheHomeHoldingTheSession(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	bin, seen := recordingOpencode(t)
	a := &Adapter{DataDir: t.TempDir(), Bin: bin}
	s := adapter.Session{CLI: "opencode", ID: "ses_x", SourcePath: filepath.Join(a.DataDir, "storage", "session", "global", "ses_x.json")}
	_, _ = a.Fork(context.Background(), s, "msg_1")
	if got, _ := os.ReadFile(seen); string(got) != "" {
		t.Fatalf("export ran with XDG_DATA_HOME=%q", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

const fixtureRollout = "sessions/2026/08/01/rollout-2026-08-01T09-00-00-aaaa1111-bbbb-2222-cccc-333344445555.jsonl"

func copyFixtureTo(t *testing.T, home string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixtureRollout))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(home, fixtureRollout)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func profileHome(t *testing.T) (*Adapter, string) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "codex", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	return &Adapter{Home: t.TempDir()}, p.Home
}

func TestProfileSessionsRecordTheirAccount(t *testing.T) {
	a, profile := profileHome(t)
	copyFixtureTo(t, profile)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Account != "work" {
		t.Fatalf("sessions = %+v, want one with Account work", sessions)
	}
}

func TestHomeWithGlobMetacharactersStillLists(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	home := filepath.Join(t.TempDir(), "codex [work]")
	copyFixtureTo(t, home)
	sessions, err := (&Adapter{Home: home}).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("listed %d sessions under a home with [ ] in its name, want 1", len(sessions))
	}
}

func TestUnreadableHomeKeepsItsKnownSessions(t *testing.T) {
	a, profile := profileHome(t)
	copyFixtureTo(t, profile)
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) != 1 {
		t.Fatalf("first scan: %v, %d sessions", err, len(first))
	}
	known := map[string]adapter.Session{first[0].SourcePath: first[0]}

	// A sessions dir the process cannot open is an unreadable home, not an
	// empty one.
	root := filepath.Join(profile, "sessions")
	if err := os.Chmod(root, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if f, err := os.Open(root); err == nil {
		_ = f.Close()
		t.Skip("running as a user who can read mode 000 directories")
	}

	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("err = %v, want a PartialError", err)
	}
	if len(got) != 1 || got[0].ID != first[0].ID {
		t.Errorf("an unreadable home erased its history: %+v", got)
	}
}

func TestForkStaysInTheSourceHome(t *testing.T) {
	a, profile := profileHome(t)
	copyFixtureTo(t, profile)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("scan: %v, %d sessions", err, len(sessions))
	}
	msgs, err := a.Messages(context.Background(), sessions[0])
	if err != nil || len(msgs) == 0 {
		t.Fatalf("messages: %v, %d", err, len(msgs))
	}
	fork, err := a.Fork(context.Background(), sessions[0], msgs[0].Anchor)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(fork.SourcePath, profile+string(filepath.Separator)) {
		t.Errorf("fork written to %s, want it under the profile home %s", fork.SourcePath, profile)
	}
	if fork.Account != "work" {
		t.Errorf("fork Account = %q, want work", fork.Account)
	}
	if entries, _ := os.ReadDir(filepath.Join(a.Home, "sessions")); len(entries) != 0 {
		t.Error("the default home received the profile's fork")
	}
}

func TestInheritedProfileHomeSessionsRecordTheirAccount(t *testing.T) {
	_, profile := profileHome(t)
	copyFixtureTo(t, profile)
	t.Setenv("CODEX_HOME", profile)
	sessions, err := New().ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Account != "work" {
		t.Fatalf("sessions = %+v, want one with Account work", sessions)
	}
}

// codex delete must run in the session's profile home, or it forgets a profile session in the default home.
func TestDeleteRunsInTheSessionsProfileHome(t *testing.T) {
	_, home := profileHome(t)
	bin := t.TempDir()
	seen := filepath.Join(bin, "home")
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nprintf %s \"$CODEX_HOME\" > "+seen+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := &Adapter{Home: t.TempDir()}
	if err := a.Delete(context.Background(), adapter.Session{CLI: "codex", ID: "x", Account: "work"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(seen); string(got) != home {
		t.Fatalf("codex delete ran with CODEX_HOME=%q, want %q", got, home)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/session"
)

// An unreadable transcript stays listed across scans until it can be read again.
func TestUnreadableTranscriptSurvivesTwoScans(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	path := filepath.Join(home, "projects", "demo", "root.jsonl")
	writeTranscript(t, path, userLine("a", "inspect this session"))
	a := &Adapter{Home: home}
	cache := &session.Cache{Version: session.CacheVersion, Meta: map[string]*session.SessionMeta{}}
	scan := func() int {
		t.Helper()
		got, err := a.ListSessions(context.Background(), adapterOpts(cache))
		r := session.ScanResult{CLIID: "claude", Sessions: got, Err: err}
		if r.Mergeable() {
			cache.Merge("claude", got)
		}
		return len(cache.Sessions)
	}
	if n := scan(); n != 1 {
		t.Fatalf("first scan listed %d", n)
	}
	// A rewrite changes the fingerprint, then the file turns unreadable.
	writeTranscript(t, path, userLine("a", "inspect this session"), userLine("b", "and more"))
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if n := scan(); n != 1 {
		t.Fatalf("second scan (first unreadable one) listed %d", n)
	}
	if n := scan(); n != 1 {
		t.Fatalf("third scan (file still unreadable) listed %d sessions; the known entry was dropped", n)
	}
}

func adapterOpts(c *session.Cache) adapter.ListOpts { return adapter.ListOpts{Known: c.KnownByPath()} }

func TestListSessionsKeepsKnownWhenProjectUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	proj := filepath.Join(home, "projects", "demo")
	writeTranscript(t, filepath.Join(proj, "root.jsonl"), userLine("a", "inspect this session"))
	a := &Adapter{Home: home}
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) != 1 {
		t.Fatalf("first scan = %d, %v", len(first), err)
	}
	if err := os.Chmod(proj, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(proj, 0o755) })

	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: map[string]adapter.Session{first[0].SourcePath: first[0]}})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) || len(got) != 1 {
		t.Fatalf("got %d sessions, err %v; want the known one kept and a PartialError", len(got), err)
	}
}

func TestListSessionsKeepsProfileSessionsWhenAccountsFailToLoad(t *testing.T) {
	swrm := t.TempDir()
	t.Setenv("SWRM_HOME", swrm)
	home := t.TempDir()
	profileHome := t.TempDir()
	writeTranscript(t, filepath.Join(home, "projects", "demo", "root.jsonl"), userLine("a", "inspect this session"))
	profileFile := filepath.Join(profileHome, "projects", "demo", "prof.jsonl")
	writeTranscript(t, profileFile, userLine("b", "profile session here"))
	if err := os.WriteFile(filepath.Join(swrm, "variants.toml"), []byte("not [valid toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{Home: home}
	known := map[string]adapter.Session{profileFile: {CLI: "claude", ID: "prof", SourcePath: profileFile}}
	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("err = %v, want a PartialError", err)
	}
	var ids []string
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	if len(got) != 2 {
		t.Fatalf("sessions = %v, want default-home session plus the known profile one", ids)
	}
}

func TestListSessionsKeepsKnownWhenTranscriptUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	path := filepath.Join(home, "projects", "demo", "root.jsonl")
	writeTranscript(t, path, userLine("a", "inspect this session"))
	a := &Adapter{Home: home}
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) != 1 {
		t.Fatalf("first scan = %d, %v", len(first), err)
	}
	known := first[0]
	known.Fingerprint = "stale"
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	got, _ := a.ListSessions(context.Background(), adapter.ListOpts{Known: map[string]adapter.Session{path: known}})
	if len(got) != 1 || got[0].ID != known.ID || got[0].Fingerprint != "" {
		t.Fatalf("got %+v; want the known session kept with no fingerprint", got)
	}
}

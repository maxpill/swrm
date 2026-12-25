// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// The exact records a seed writes, ids masked. A change here needs a fresh live resume check.
const wantSeed = `{"parentUuid":null,"isSidechain":false,"type":"user","message":{"role":"user","content":"Handoff from Codex CLI: t\nhello"},"uuid":"U","timestamp":"2026-10-11T12:00:00.000Z","userType":"external","entrypoint":"cli","cwd":"/w","sessionId":"S","version":"2.1.296","gitBranch":"main"}
{"parentUuid":"U","isSidechain":false,"type":"assistant","message":{"id":"M","type":"message","role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":0,"output_tokens":0}},"uuid":"U","timestamp":"2026-10-11T12:00:00.001Z","userType":"external","entrypoint":"cli","cwd":"/w","sessionId":"S","version":"2.1.296","gitBranch":"main"}
{"type":"custom-title","customTitle":"t","sessionId":"S"}
`

func TestSeedWritesTheVerifiedRecordShape(t *testing.T) {
	home := t.TempDir()
	a := &Adapter{Home: filepath.Join(home, "default")}
	s, err := a.Seed(context.Background(), adapter.SeedRequest{
		Cwd: "/w", Branch: "main", Title: "t", Version: "2.1.296 (Claude Code)",
		Env:   []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(home, "profile")},
		Turns: []adapter.SeedTurn{{User: true, Text: "Handoff from Codex CLI: t\nhello"}, {Text: "done"}},
		Now:   time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "profile", "projects", "-w", s.ID+".jsonl"); s.SourcePath != want {
		t.Fatalf("seeded into %s, want the env's home %s", s.SourcePath, want)
	}
	data, err := os.ReadFile(s.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(string(data), s.ID, "S")
	got = regexp.MustCompile(`"msg_[0-9a-f]{24}"`).ReplaceAllString(got, `"M"`)
	got = regexp.MustCompile(`"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"`).ReplaceAllString(got, `"U"`)
	if got != wantSeed {
		t.Fatalf("seeded transcript:\n%s\nwant:\n%s", got, wantSeed)
	}
	if st, _ := os.Stat(s.SourcePath); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode().Perm())
	}
}

func TestUnseedRemovesOnlyASeededTranscript(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	other := filepath.Join(t.TempDir(), "x.jsonl")
	_ = os.WriteFile(other, []byte("{}\n"), 0o600)
	if err := a.Unseed(context.Background(), adapter.Session{ID: "x", SourcePath: other}, nil); err == nil {
		t.Fatal("Unseed removed a file outside the home")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("the outside file is gone")
	}
}

func TestReferenceSessionSkipsSeeds(t *testing.T) {
	a := fixtureAdapter(t)
	s, err := a.Seed(context.Background(), adapter.SeedRequest{Cwd: "/Users/test/proj", Title: "t",
		Turns: []adapter.SeedTurn{{User: true, Text: adapter.HandoffPrefix + "x: t"}, {Text: "ok"}}, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := a.ReferenceSession(nil, "")
	if !ok || ref == s.SourcePath || !strings.HasSuffix(ref, "11111111-2222-3333-4444-555555555555.jsonl") {
		t.Fatalf("reference = %q %v, want the vendor-written fixture", ref, ok)
	}
}

func TestForkCommandOnlyForTheDefaultAccountOnClaude(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	spec, err := a.ForkCommand(adapter.Session{ID: "abc", Cwd: "/w", Model: "claude-opus-5-5"})
	if err != nil || !slices.Equal(spec.Args, []string{"-r", "abc", "--fork-session"}) || spec.Dir != "/w" {
		t.Fatalf("fork = %+v, %v", spec, err)
	}
	for _, s := range []adapter.Session{{ID: "a", Account: "work"}, {ID: "b", Model: "MiniMax-M3"}, {ID: "c"}} {
		if _, err := a.ForkCommand(s); !errors.Is(err, adapter.ErrNotSupported) {
			t.Errorf("fork of %+v = %v, want ErrNotSupported", s, err)
		}
	}
	if h, _ := a.HeadlessCommand("/w"); !slices.Equal(h.Args, []string{"-p", "--no-session-persistence"}) || h.Dir != "/w" {
		t.Errorf("headless = %+v", h)
	}
}

func TestSeedFilesUnderTheResolvedCwd(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{Home: t.TempDir()}
	s, err := a.Seed(context.Background(), adapter.SeedRequest{Cwd: link, Title: "t",
		Turns: []adapter.SeedTurn{{User: true, Text: "x"}, {Text: "y"}}, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(real)
	if want := filepath.Join(a.Home, "projects", pathKey(resolved)); filepath.Dir(s.SourcePath) != want || s.Cwd != resolved {
		t.Errorf("seeded at %s (cwd %s), want under %s", s.SourcePath, s.Cwd, want)
	}
}

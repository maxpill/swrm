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
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

const legacyFixtureID = "aaaa1111-bbbb-2222-cccc-333344445555"

// fixtureAdapter's newest rollout is the current-shape one, which is what
// ReferenceSession must pick.
func fixtureAdapter(t *testing.T) *Adapter {
	home := conformance.CopyTree(t, "testdata")
	newest := filepath.Join(home, "sessions/2026/10/10/rollout-2026-10-10T08-00-00-dddd1111-eeee-4222-8fff-666677778888.jsonl")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(newest, future, future); err != nil {
		t.Fatal(err)
	}
	return &Adapter{Home: home}
}

func legacySession(t *testing.T, a *Adapter) adapter.Session {
	t.Helper()
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.ID == legacyFixtureID {
			return s
		}
	}
	t.Fatalf("fixture session %s not listed", legacyFixtureID)
	return adapter.Session{}
}

func TestConformance(t *testing.T) {
	conformance.Run(t, fixtureAdapter(t))
}

func TestListSessions(t *testing.T) {
	sessions, err := fixtureAdapter(t).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("got %d sessions, want 2", len(sessions))
	}
	s := legacySession(t, fixtureAdapter(t))
	if s.ID != legacyFixtureID {
		t.Errorf("ID = %q — must come from session_meta, not the filename", s.ID)
	}
	if s.Cwd != "/Users/test/proj" {
		t.Errorf("Cwd = %q", s.Cwd)
	}
	if s.Title != "refactor the parser to handle unicode" {
		t.Errorf("Title = %q — injected <...> user blocks must be skipped", s.Title)
	}
}

func TestResumeCommand(t *testing.T) {
	spec, err := fixtureAdapter(t).ResumeCommand(adapter.Session{ID: "abc", Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Args) != 2 || spec.Args[0] != "resume" || spec.Args[1] != "abc" {
		t.Errorf("Args = %v", spec.Args)
	}
}

func TestPreview(t *testing.T) {
	a := fixtureAdapter(t)
	p, err := a.Preview(context.Background(), legacySession(t, a), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"▸ You", "▸ Codex", "refactor the parser"} {
		if !strings.Contains(p, want) {
			t.Errorf("preview missing %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "recommended_plugins") {
		t.Error("preview leaked injected block")
	}
}

// session_meta names only the provider ("openai"), which is not a model. The
// model lives in turn_context, and a blank column beats a wrong one.
func TestSessionReportsAModelNotAProvider(t *testing.T) {
	a := fixtureAdapter(t)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	s := sessions[0]

	if s.Model == "openai" {
		t.Error("Model is the provider — session_meta.model_provider is not a model")
	}
	if s.Model != "gpt-5.6-terra" {
		t.Errorf("Model = %q, want gpt-5.6-terra from turn_context", s.Model)
	}
	if s.Branch != "main" {
		t.Errorf("Branch = %q, want main from session_meta.git", s.Branch)
	}
}

// Git is only recorded when the session ran inside a repository, so a rollout
// from /tmp legitimately has none and must report blank rather than fail.
func TestRolloutWithoutGitReportsNoBranch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout-2026-08-01T09-00-00-cafe1111-2222-3333-4444-555555555555.jsonl")
	lines := []string{
		`{"timestamp":"2026-08-01T09:00:00Z","type":"session_meta","payload":{"id":"cafe1111-2222-3333-4444-555555555555","cwd":"/tmp","model_provider":"openai"}}`,
		`{"timestamp":"2026-08-01T09:00:01Z","type":"turn_context","payload":{"model":"gpt-5.6-terra"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := scanRollout(context.Background(), path)
	if m.branch != "" {
		t.Errorf("branch = %q, want blank for a rollout with no git block", m.branch)
	}
	if m.model != "gpt-5.6-terra" {
		t.Errorf("model = %q", m.model)
	}
}

func TestConfigTargetsLinksSkillsIntoAgentsDir(t *testing.T) {
	root := t.TempDir()
	tg := (&Adapter{Home: filepath.Join(root, ".codex")}).ConfigTargets()
	if tg.SkillsDir != filepath.Join(root, ".agents", "skills") {
		t.Errorf("SkillsDir = %s, want $HOME/.agents/skills", tg.SkillsDir)
	}
	if len(tg.LegacySkillsDirs) != 1 || tg.LegacySkillsDirs[0] != filepath.Join(root, ".codex", "skills") {
		t.Errorf("LegacySkillsDirs = %v", tg.LegacySkillsDirs)
	}
}

func TestForHomeDerivesTargetsFromTheNewHome(t *testing.T) {
	home := t.TempDir()
	got := New().ForHome(home).ConfigTargets()
	if got.RulesFile != filepath.Join(home, "AGENTS.md") || got.MCP.Path != filepath.Join(home, "config.toml") || got.Hooks.ConfigPath != filepath.Join(home, "hooks.json") {
		t.Errorf("targets not rooted at %s: %+v", home, got)
	}
}

func TestScanRolloutReportsReadError(t *testing.T) {
	if _, err := scanRollout(context.Background(), t.TempDir()); err == nil {
		t.Fatal("reading a directory as a rollout reported no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := filepath.Join(t.TempDir(), "r.jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanRollout(ctx, p); err == nil {
		t.Fatal("cancelled context was ignored")
	}
}

func TestListSessionsKeepsKnownUnderUnreadableDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	a := fixtureAdapter(t)
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) != 2 {
		t.Fatalf("first scan = %d, %v", len(first), err)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		known[s.SourcePath] = s
	}
	day := filepath.Dir(first[0].SourcePath)
	if err := os.Chmod(day, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(day, 0o755) })

	got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	var partial *adapter.PartialError
	if !errors.As(err, &partial) || len(got) != 2 {
		t.Fatalf("got %d sessions, err %v; want both kept and a PartialError", len(got), err)
	}
}

func TestListSessionsKeepsKnownWhenRolloutUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	a := fixtureAdapter(t)
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(first) != 2 {
		t.Fatalf("first scan = %d, %v", len(first), err)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		s.Fingerprint = "stale"
		known[s.SourcePath] = s
	}
	path := first[0].SourcePath
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	got, _ := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	if len(got) != 2 {
		t.Fatalf("got %d sessions; want the unreadable one kept", len(got))
	}
	for _, s := range got {
		if s.SourcePath == path && s.Fingerprint != "" {
			t.Fatalf("unreadable rollout kept fingerprint %q; it must be retried", s.Fingerprint)
		}
	}
}

func TestConfigTargetsReserveTheDefaultAgentRole(t *testing.T) {
	spec := (&Adapter{}).ConfigTargets().Agents
	if !spec.Reserves("default") {
		t.Error("default not reserved")
	}
	if spec.Reserves("explorer") {
		t.Error("explorer is a role a user agent may deliberately replace")
	}
}

// scanRollout makes one streaming pass over a rollout for its header, the last
// model, the last timestamp, a message count and a title.
func scanRollout(ctx context.Context, path string) (rolloutMeta, error) {
	m, _, err := resumeRollout(ctx, path, nil, adapter.SourceState{}, false)
	return m, err
}

// Codex 0.178 refuses to resume or fork with --add-dir.
func TestHandoffDirIsNotGranted(t *testing.T) {
	if _, ok := any(New()).(adapter.ExtraDirs); ok {
		t.Error("codex takes extra dirs, which codex resume refuses")
	}
}

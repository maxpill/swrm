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
)

func seedReq(env []string) adapter.SeedRequest {
	return adapter.SeedRequest{
		Cwd: "/work/proj", Branch: "feat", Title: "t", Env: env, Version: "codex-cli 0.163.0",
		Turns: []adapter.SeedTurn{{User: true, Text: adapter.HandoffPrefix + "Claude: t"}, {Text: "ok"}, {User: true, Text: "go on"}},
		Now:   time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC),
	}
}

func TestSeedHonoursCodexHomeAndShape(t *testing.T) {
	a := fixtureAdapter(t)
	other := t.TempDir()
	s, err := a.Seed(context.Background(), seedReq([]string{"CODEX_HOME=/nope", "CODEX_HOME=" + other}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.SourcePath, filepath.Join(other, "sessions", "2026", "10", "11")+"/rollout-2026-10-11T") {
		t.Errorf("path = %s", s.SourcePath)
	}
	if st, _ := os.Stat(s.SourcePath); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode())
	}
	shape, err := a.ShapeOf(s.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(shape["session_meta"], "history_mode") || contains(shape["session_meta"], "git") || !contains(shape["line"], "ordinal") {
		t.Errorf("shape = %v", shape)
	}
	raw, _ := os.ReadFile(s.SourcePath)
	if !strings.Contains(string(raw), `"git":{"branch":"feat"}`) {
		t.Errorf("branch not written to session_meta.git")
	}
	if !strings.Contains(string(raw), `"cli_version":"0.163.0"`) {
		t.Errorf("cli_version not taken from Version: %s", raw[:200])
	}
	if strings.Count(string(raw), `"task_complete"`) != 1 {
		t.Errorf("trailing user turn must not complete")
	}
	msgs, err := a.Messages(context.Background(), s)
	if err != nil || len(msgs) != 3 {
		t.Fatalf("msgs = %d, %v", len(msgs), err)
	}
	if ref, ok := a.ReferenceSession([]string{"CODEX_HOME=" + other}, ""); ok {
		t.Errorf("a home holding only seeds has no reference, got %s", ref)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestUnseedRefusesForeignPaths(t *testing.T) {
	a := fixtureAdapter(t)
	legacy := legacySession(t, a)
	if err := a.Unseed(context.Background(), legacy, nil); err != nil {
		// the fixture's legacy rollout is a rollout under the home; Unseed is path-guarded only
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "rollout-x.jsonl")
	_ = os.WriteFile(outside, nil, 0o600)
	if err := a.Unseed(context.Background(), adapter.Session{SourcePath: outside}, nil); err == nil {
		t.Error("removed a file outside the home")
	}
	notRollout := filepath.Join(a.Home, "sessions", "config.toml")
	_ = os.WriteFile(notRollout, nil, 0o600)
	if err := a.Unseed(context.Background(), adapter.Session{SourcePath: notRollout}, nil); err == nil {
		t.Error("removed a file not named rollout-*.jsonl")
	}
}

func TestForkAndHeadlessCommands(t *testing.T) {
	a := fixtureAdapter(t)
	spec, err := a.ForkCommand(adapter.Session{ID: "abc", Cwd: "/w"})
	if err != nil || len(spec.Args) != 2 || spec.Args[0] != "fork" || spec.Args[1] != "abc" || spec.Dir != "/w" {
		t.Errorf("fork = %+v, %v", spec, err)
	}
	if _, err := a.ForkCommand(adapter.Session{ID: "abc", Account: "work"}); !errors.Is(err, adapter.ErrNotSupported) {
		t.Errorf("profile fork err = %v", err)
	}
	h, err := a.HeadlessCommand("/w")
	if err != nil || strings.Join(h.Args, " ") != "exec --ephemeral --skip-git-repo-check -" || h.Dir != "/w" {
		t.Errorf("headless = %+v, %v", h, err)
	}
}

// Codex records session_meta.git only inside a repository, so a vendor
// rollout from outside one is no evidence that the seed's git key is stale.
func TestSeedGitIsNotDriftAgainstARolloutWithoutGit(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl",
		`{"timestamp":"2026-09-01T10:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"session_id":"`+newID+`","id":"`+newID+`","timestamp":"2026-09-01T10:00:00.000Z","cwd":"/tmp","originator":"codex_cli_rs","cli_version":"0.179.0","source":"cli","model_provider":"openai","history_mode":"paginated"}}`)
	a := &Adapter{Home: home}
	s, err := a.Seed(context.Background(), seedReq(nil))
	if err != nil {
		t.Fatal(err)
	}
	ours, err := a.ShapeOf(s.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := a.ReferenceSession(nil, s.SourcePath)
	if !ok {
		t.Fatal("no reference rollout")
	}
	vendor, err := a.ShapeOf(ref)
	if err != nil {
		t.Fatal(err)
	}
	if drift := adapter.ShapeDrift(ours, vendor); len(drift) > 0 {
		t.Errorf("drift = %v; git is optional in session_meta", drift)
	}
}

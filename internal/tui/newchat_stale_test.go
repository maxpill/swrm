// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

// A target resolved at TUI start for a variant deleted since must not launch
// with that stale environment.
func TestStartNewChatRefusesADeletedVariantsStaleEnv(t *testing.T) {
	registerFakeAdapter()
	registerSpyOnce.Do(func() { adapter.Register(launchSpyAdapter{}) })
	s := newTestSessions(t)
	s.newChatTargets = []newChatTarget{{id: "preset:gone", label: "gone", cli: "fakelaunchspy", variant: "gone", env: []string{"ANTHROPIC_BASE_URL=https://stale"}}}
	s.newChatBackend, s.detected = "preset:gone", true
	got, ok := drain(s.startNewChat()).(resumeFailedMsg)
	if !ok || got.err == nil || !strings.Contains(got.err.Error(), "no profile fakelaunchspy@gone") {
		t.Fatalf("command produced %#v, want a no-profile failure", got)
	}
}

// The TUI launch fails over to a spare account when the default is out of plan, as `swrm claude` does.
func TestStartNewChatFailsOverLikeADirectLaunch(t *testing.T) {
	hermeticHome(t)
	s := newTestSessions(t) // moves SWRM_HOME, so before the accounts are saved
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Reset([]adapter.Adapter{fakeClaudeAdapter{}})

	bin, full, spare := t.TempDir(), filepath.Join(t.TempDir(), "full"), filepath.Join(t.TempDir(), "spare")
	script := "#!/bin/sh\ncase \"$CLAUDE_CONFIG_DIR\" in */full) echo 'Current session: 100% used';; *) echo 'Current session: 5% used';; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	vs := &variant.Store{Variants: []variant.Variant{
		{CLI: "claude", Name: "work", Home: full, Default: true, Failover: []string{"spare"}},
		{CLI: "claude", Name: "spare", Home: spare},
	}}
	if err := vs.Save(); err != nil {
		t.Fatal(err)
	}

	s.Update(drain(s.newChatTargetsCmd()))
	got, ok := drain(s.startNewChat()).(resumeMsg)
	if !ok || !slices.Contains(got.env, "CLAUDE_CONFIG_DIR="+spare) || !strings.Contains(got.note, "switching to @spare") {
		t.Fatalf("launch = %T with note %q, want the spare account and a note", got, got.note)
	}
}

func newChatAccountsFixture(t *testing.T) (s *sessionsScreen, full, spare, proj string) {
	t.Helper()
	hermeticHome(t)
	proj = t.TempDir()
	t.Chdir(proj)
	s = newTestSessions(t)
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Reset([]adapter.Adapter{fakeClaudeAdapter{}})
	bin := t.TempDir()
	full, spare = filepath.Join(t.TempDir(), "full"), filepath.Join(t.TempDir(), "spare")
	script := "#!/bin/sh\ncase \"$CLAUDE_CONFIG_DIR\" in */full) echo 'Current session: 100% used';; *) echo 'Current session: 5% used';; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return s, full, spare, proj
}

// The project's account is preselected ahead of a saved choice, and an
// untouched row launches through the direct-launch path.
func TestNewChatPreselectsTheProjectBindingAndFailsOver(t *testing.T) {
	s, full, spare, proj := newChatAccountsFixture(t)
	vs := &variant.Store{Variants: []variant.Variant{
		{CLI: "claude", Name: "main", Home: spare, Default: true},
		{CLI: "claude", Name: "work", Home: full, Failover: []string{"spare"}},
		{CLI: "claude", Name: "spare", Home: spare + "2"},
	}, Projects: map[string]map[string]string{proj: {"claude": "work"}}}
	if err := vs.Save(); err != nil {
		t.Fatal(err)
	}
	s.Update(uiStateMsg{cli: "claude@main"})
	s.Update(drain(s.newChatTargetsCmd()))
	if tg, _ := s.newChatTarget(s.newChatBackend); tg.variant != "work" {
		t.Fatalf("preselected %q, want the bound work account", tg.id)
	}
	got, ok := drain(s.startNewChat()).(resumeMsg)
	if !ok || !slices.Contains(got.env, "CLAUDE_CONFIG_DIR="+spare+"2") {
		t.Fatalf("launch = %#v, want a failover to spare", got)
	}
}

// A folder bound to the default account is still bound: the saved choice loses.
func TestNewChatBindingToTheDefaultBeatsTheSavedChoice(t *testing.T) {
	s, full, spare, proj := newChatAccountsFixture(t)
	vs := &variant.Store{Variants: []variant.Variant{
		{CLI: "claude", Name: "main", Home: spare, Default: true},
		{CLI: "claude", Name: "work", Home: full},
	}, Projects: map[string]map[string]string{proj: {"claude": "main"}}}
	if err := vs.Save(); err != nil {
		t.Fatal(err)
	}
	s.Update(uiStateMsg{cli: "claude@work"})
	s.Update(drain(s.newChatTargetsCmd()))
	if tg, _ := s.newChatTarget(s.newChatBackend); tg.variant != "main" {
		t.Fatalf("preselected %q, want the bound main account", tg.id)
	}
}

// A picked account launches exactly that one, even out of plan.
func TestNewChatPickedAccountLaunchesExactlyThatOne(t *testing.T) {
	s, full, spare, _ := newChatAccountsFixture(t)
	vs := &variant.Store{Variants: []variant.Variant{
		{CLI: "claude", Name: "main", Home: spare, Default: true},
		{CLI: "claude", Name: "work", Home: full, Failover: []string{"main"}},
	}}
	if err := vs.Save(); err != nil {
		t.Fatal(err)
	}
	s.Update(drain(s.newChatTargetsCmd()))
	for i := 0; i < 4; i++ {
		if tg, _ := s.newChatTarget(s.newChatBackend); tg.variant == "work" {
			break
		}
		s.cycleBackend(1)
	}
	got, ok := drain(s.startNewChat()).(resumeMsg)
	if !ok || !slices.Contains(got.env, "CLAUDE_CONFIG_DIR="+full) || got.note != "" {
		t.Fatalf("launch = %#v, want exactly work", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

func switchTargets() []newChatTarget {
	return []newChatTarget{
		{id: "claude", label: "claude", cli: "claude"},
		{id: "account:claude:work", label: "claude (@work)", cli: "claude", variant: "work"},
		{id: "codex", label: "codex", cli: "codex"},
		{id: "account:codex:work", label: "codex (@work)", cli: "codex", variant: "work"},
	}
}

func TestSwitchOfOtherCLIKeepsNewChatBackend(t *testing.T) {
	s := newTestSessions(t)
	s.newChatTargets = switchTargets()
	s.newChatBackend, s.savedBackend = "claude", "claude"
	if cmd := s.applyVariantSwitched(variantSwitchedMsg{note: "switched", cli: "codex", name: "work"}); cmd == nil {
		t.Fatal("a switch did not reload the new-chat targets")
	}
	s.Update(newChatTargetsMsg{targets: switchTargets(), gen: s.targetsReq})
	if s.newChatBackend != "claude" {
		t.Errorf("switching codex hijacked the claude backend: %q", s.newChatBackend)
	}
}

func TestSwitchOfSameCLIRepointsOnceTargetsLand(t *testing.T) {
	s := newTestSessions(t)
	s.newChatTargets = switchTargets()
	s.newChatBackend, s.savedBackend = "claude", "claude"
	s.applyVariantSwitched(variantSwitchedMsg{note: "switched", cli: "claude", name: "work"})
	s.Update(newChatTargetsMsg{targets: switchTargets(), gen: s.targetsReq})
	if s.newChatBackend != "account:claude:work" {
		t.Errorf("backend = %q, want the new claude default", s.newChatBackend)
	}
}

func TestSwitchConfirmsWithoutResolvingTargets(t *testing.T) {
	hermeticHome(t)
	if msg := switchVariant("claude", "standard", false); msg.err != nil || msg.picker || msg.targets != nil {
		t.Errorf("a switch from the clis screen resolved targets itself: %+v", msg)
	}
}

func TestStaleNewChatTargetsAreDropped(t *testing.T) {
	s := newTestSessions(t)
	s.newChatTargetsCmd()
	s.newChatTargetsCmd()
	s.Update(newChatTargetsMsg{targets: []newChatTarget{{id: "old", cli: "old"}}, gen: 1})
	if _, ok := s.newChatTarget("old"); ok {
		t.Error("an older targets load overwrote a newer request")
	}
	s.Update(newChatTargetsMsg{targets: switchTargets(), gen: 2})
	if _, ok := s.newChatTarget("account:codex:work"); !ok {
		t.Error("the latest targets load was not applied")
	}
}

func TestStaleCostsAreDropped(t *testing.T) {
	s := newTestSessions(t)
	s.costsCmd()
	s.costsCmd()
	s.Update(costsMsg{costs: map[string]float64{"claude/aaa": 1}, gen: 1})
	if s.costs != nil {
		t.Errorf("an older costs result was applied: %v", s.costs)
	}
	s.Update(costsMsg{costs: map[string]float64{"claude/aaa": 2}, gen: 2})
	if s.costs["claude/aaa"] != 2 {
		t.Errorf("latest costs not applied: %v", s.costs)
	}
}

func TestStaleStatsSameRangeIsDropped(t *testing.T) {
	r := newTestRoot(t)
	st := r.screens[ScreenStats].(*statsScreen)
	st.statsCmd(false)
	st.statsCmd(true)
	st.busy = true
	r.Update(statsMsg{rng: st.rng, gen: 1})
	if !st.busy {
		t.Error("an older stats result settled the screen")
	}
	r.Update(statsMsg{rng: st.rng, gen: 2})
	if st.busy {
		t.Error("latest stats result not applied")
	}
}

func TestConcurrentUIStateWritesKeepBothFields(t *testing.T) {
	hermeticHome(t)
	for range 50 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); saveUIStateCmd("claude")() }()
		go func() {
			defer wg.Done()
			_ = config.UpdateUIState(func(st *config.UIState) { st.LastHandoffTarget = "codex" })
		}()
		wg.Wait()
		st := config.LoadUIState()
		if st.NewChatBackend != "claude" || st.LastHandoffTarget != "codex" {
			t.Fatalf("a concurrent write was lost: %+v", st)
		}
		if err := (config.UIState{}).Save(); err != nil {
			t.Fatal(err)
		}
	}
}

// Standard claude from inside a claude@work shell must not inherit the
// profile's CLAUDE_CONFIG_DIR.
func TestNewChatStandardStripsInheritedProfileHome(t *testing.T) {
	for _, tc := range []struct {
		name     string
		variants string
	}{
		{"pinned standard", "[[variant]]\n  cli = \"claude\"\n  name = \"work\"\n  home = \"" + "%s" + "\"\n"},
		{"resolved standard", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hermeticHome(t)
			r := newTestRoot(t)
			prev := slices.Clone(adapter.All())
			t.Cleanup(func() { adapter.Reset(prev) })
			adapter.Reset([]adapter.Adapter{fakeClaudeAdapter{}})
			work := filepath.Join(config.Home(), "accounts", "claude", "work")
			t.Setenv("CLAUDE_CONFIG_DIR", work)
			body := tc.variants
			if body != "" {
				body = fmt.Sprintf(body, work)
			}
			if err := os.MkdirAll(config.Home(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			s := r.screens[ScreenSessions].(*sessionsScreen)
			s.newChatTargets = loadNewChatTargets()
			s.newChatBackend, s.detected = "claude", true
			got, ok := press(t, r, "enter").(resumeMsg)
			if !ok {
				t.Fatal("enter did not launch")
			}
			if got.env == nil {
				t.Fatal("standard launch passed no env, so the shell's profile home is inherited")
			}
			if slices.Contains(got.env, "CLAUDE_CONFIG_DIR="+work) {
				t.Errorf("standard launch kept the profile home: %v", got.env)
			}
		})
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

func TestStalePickerSwitchDoesNotRepointPastANewerOne(t *testing.T) {
	s := newTestSessions(t)
	s.newChatTargets = switchTargets()
	s.newChatBackend = "claude"
	s.targetsReq = 2
	s.applyVariantSwitched(variantSwitchedMsg{picker: true, gen: 2, cli: "claude", name: "work",
		targets: switchTargets(), targetID: "account:claude:work"})
	s.applyVariantSwitched(variantSwitchedMsg{picker: true, gen: 1, cli: "claude", name: "standard",
		targets: switchTargets(), targetID: "claude"})
	if s.repoint != nil {
		t.Errorf("an older switch was queued over a newer applied one: %+v", s.repoint)
	}
	if s.newChatBackend != "account:claude:work" {
		t.Errorf("backend = %q", s.newChatBackend)
	}
}

func TestNewChatTargetsRespectAChosenBackend(t *testing.T) {
	s := newTestSessions(t)
	s.newChatTargets = switchTargets()
	s.savedBackend = "claude"
	s.newChatBackend = "codex"
	s.backendChosen = true
	s.Update(newChatTargetsMsg{targets: switchTargets(), gen: s.targetsReq})
	if s.newChatBackend != "codex" {
		t.Errorf("the targets reload overrode the chosen backend: %q", s.newChatBackend)
	}
}

func TestFailedAccountSwitchReloadsTheTargets(t *testing.T) {
	s := newTestSessions(t)
	before := s.targetsReq
	cmd := s.applyVariantSwitched(variantSwitchedMsg{err: context.DeadlineExceeded})
	if cmd == nil || s.targetsReq != before+1 {
		t.Fatalf("a failed switch left the targets load dropped: cmd=%v req %d→%d", cmd != nil, before, s.targetsReq)
	}
}

func TestPresetTargetsResolveInACommandNotAtConstruction(t *testing.T) {
	hermeticHome(t)
	t.Setenv("MINIMAX_API_KEY", "k")
	if err := os.MkdirAll(config.Home(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(`
[[variant]]
  cli = "claude"
  name = "minimax"
  env = [
    "ANTHROPIC_AUTH_TOKEN=$MINIMAX_API_KEY",
  ]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	registerFakeAdapter()
	s := newSessionsScreen(NewTheme())
	for _, id := range s.newChatTargetIDs() {
		if strings.HasPrefix(id, "preset:") {
			t.Fatalf("preset %q resolved while constructing the screen", id)
		}
	}
	msg, ok := s.newChatTargetsCmd()().(newChatTargetsMsg)
	if !ok {
		t.Fatal("command did not deliver newChatTargetsMsg")
	}
	s.Update(msg)
	if _, ok := s.newChatTarget("preset:minimax"); !ok {
		t.Errorf("preset missing after the targets message landed: %v", s.newChatTargetIDs())
	}
}

var launchSpyCalls atomic.Int32

type launchSpyAdapter struct{ fakeResumeAdapter }

func (launchSpyAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakelaunchspy", DisplayName: "spy", Binary: "spy"}
}

func (launchSpyAdapter) LaunchCommand(_ string, extra []string) (process.Spec, error) {
	launchSpyCalls.Add(1)
	return process.Spec{Cmd: "spy", Args: extra}, nil
}

var registerSpyOnce sync.Once

func TestStartNewChatDoesNoWorkInUpdate(t *testing.T) {
	registerFakeAdapter()
	registerSpyOnce.Do(func() { adapter.Register(launchSpyAdapter{}) })
	s := newTestSessions(t)
	s.newChatTargets = loadNewChatTargets()
	s.newChatBackend, s.detected = "fakelaunchspy", true
	launchSpyCalls.Store(0)
	cmd := s.startNewChat()
	if n := launchSpyCalls.Load(); n != 0 {
		t.Fatalf("LaunchCommand ran inside Update (%d calls); binary lookup is disk I/O", n)
	}
	if got, ok := drain(cmd).(resumeMsg); !ok || got.cli != "fakelaunchspy" {
		t.Fatalf("command produced %#v, want resumeMsg", got)
	}
	if launchSpyCalls.Load() != 1 {
		t.Error("LaunchCommand never ran")
	}
}

func TestVariantPickerLoadedIgnoredWhenAnotherModalOpened(t *testing.T) {
	s := newTestSessions(t)
	s.handoff = &handoffState{}
	s.Update(variantPickerLoadedMsg{})
	if s.handoff == nil || s.accountPicker != nil {
		t.Errorf("late variant picker replaced the open handoff modal")
	}
}

func TestNewChatWhileALaunchIsPendingIsIgnored(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.newChatBackend, s.detected = "fakeresume", true
	if _, cmd := r.Update(keyMsg("enter")); cmd == nil {
		t.Fatal("enter did not start the new chat")
	}
	if !strings.Contains(ansi.Strip(s.Status()), "fakeresume") {
		t.Errorf("status = %q, want it to say the launch is under way", ansi.Strip(s.Status()))
	}
	if _, cmd := r.Update(keyMsg("enter")); cmd != nil {
		t.Error("a second enter started a second launch")
	}
}

// Inside a preset session the parent preset's values are in swrm's own environment.
// A launch drops them before resolving $VAR, so the picker must too.
func TestNewChatTargetsResolveVarsLikeALaunch(t *testing.T) {
	hermeticHome(t)
	registerFakeAdapter()
	t.Setenv("PARENT_KEY", "leak")
	t.Setenv(variant.EnvMarker, "PARENT_KEY")
	writeVariants(t, `
[[variant]]
  cli = "claude"
  name = "child"
  env = ["ANTHROPIC_AUTH_TOKEN=$PARENT_KEY"]
`)
	var child *newChatTarget
	for _, tg := range loadNewChatTargets() {
		if tg.id == "preset:child" {
			child = &tg
		}
	}
	if child == nil {
		t.Fatal("preset:child is not offered")
	}
	if child.err == nil || slices.Contains(child.env, "ANTHROPIC_AUTH_TOKEN=leak") {
		t.Errorf("target resolved $PARENT_KEY from the parent preset: env=%v err=%v", child.env, child.err)
	}
	if _, err := forkLaunchTarget(adapter.Session{CLI: "claude", ID: "x", Account: "child"}); err == nil {
		t.Error("the fork target resolved $PARENT_KEY from the parent preset")
	}
}

// What the picker carries is still the variant's own overlay.
func TestNewChatTargetsCarryTheVariantOverlay(t *testing.T) {
	hermeticHome(t)
	registerFakeAdapter()
	t.Setenv("MINIMAX_API_KEY", "k")
	writeVariants(t, `
[[variant]]
  cli = "claude"
  name = "minimax"
  env = ["ANTHROPIC_AUTH_TOKEN=$MINIMAX_API_KEY", "ANTHROPIC_MODEL=MiniMax-M3"]
`)
	for _, tg := range loadNewChatTargets() {
		switch tg.id {
		case "preset:minimax":
			if tg.err != nil || !slices.Contains(tg.env, "ANTHROPIC_AUTH_TOKEN=k") || !slices.Contains(tg.env, "ANTHROPIC_MODEL=MiniMax-M3") {
				t.Errorf("minimax env=%v err=%v", tg.env, tg.err)
			}
			if slices.ContainsFunc(tg.env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }) {
				t.Errorf("the overlay carries the whole environment: %v", tg.env)
			}
		case "claude":
			if len(tg.env) != 0 {
				t.Errorf("the standard target has env %v", tg.env)
			}
		}
	}
}

func writeVariants(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(config.Home(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// @ opens the profile picker; the concept is a profile (`swrm profile`).
func TestAtKeyNamesProfiles(t *testing.T) {
	if got := newSessionsKeys().Accounts.Help().Desc; got != "profiles" {
		t.Errorf("@ says %q, want profiles", got)
	}
}

// A Codex-only user's new chat starts on codex, and ←/→ skips CLIs that are
// not installed.
func TestNewChatOffersOnlyInstalledCLIs(t *testing.T) {
	s := newTestSessions(t)
	s.Update(newChatTargetsMsg{targets: switchTargets(), installed: map[string]bool{"codex": true}, gen: s.targetsReq})
	if s.newChatBackend != "codex" {
		t.Fatalf("new chat starts on %q, want codex", s.newChatBackend)
	}
	seen := map[string]bool{}
	for range 4 {
		s.cycleBackend(1)
		tg, _ := s.newChatTarget(s.newChatBackend)
		seen[tg.cli] = true
	}
	if seen["claude"] {
		t.Error("←/→ reached claude, which is not installed")
	}
	s.Update(uiStateMsg{cli: "account:claude:work"})
	if tg, _ := s.newChatTarget(s.newChatBackend); tg.cli != "codex" {
		t.Errorf("a saved choice of an uninstalled CLI took the row: %q", s.newChatBackend)
	}
}

// Detection runs in the targets command, never in Update.
func TestNewChatTargetsCarryWhatIsInstalled(t *testing.T) {
	hermeticHome(t)
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Reset([]adapter.Adapter{fakeResumeAdapter{}, fakeClaudeAdapter{}})
	s := newTestSessions(t)
	msg, ok := drain(s.newChatTargetsCmd()).(newChatTargetsMsg)
	if !ok || !msg.installed["claude"] || msg.installed["fakeresume"] {
		t.Fatalf("installed = %v", msg.installed)
	}
}

// Until detection lands, enter does not launch a default nobody picked: it may
// be a CLI that is not there.
func TestNewChatWaitsForDetectionBeforeLaunchingTheDefault(t *testing.T) {
	s := newTestSessions(t)
	if cmd := s.startNewChat(); cmd != nil {
		t.Fatalf("enter launched before detection: %#v", drain(cmd))
	}
	if !strings.Contains(s.note, "installed") {
		t.Errorf("note = %q, want it to say what it waits for", s.note)
	}
}

func TestAccountPickerKeepsSelectionOnScreen(t *testing.T) {
	c := account.CLIStatus{ID: "claude", Detection: adapter.Detection{Installed: true}}
	for i := range 30 {
		c.Profiles = append(c.Profiles, account.Status{Variant: variant.Variant{CLI: "claude", Name: fmt.Sprintf("v%02d", i)}})
	}
	p := newAccountPickerState([]account.CLIStatus{c})
	for _, idx := range []int{0, 15, 29} {
		name := fmt.Sprintf("v%02d", idx)
		p.list.selectTarget("claude@" + name)
		out := p.View(NewTheme(), narrowWidth, 24-chromeHeight-2, fixtureTime)
		if !strings.Contains(out, "❯ ") || !strings.Contains(out, name) {
			t.Errorf("%s not visible:\n%s", name, out)
		}
		if n := strings.Count(out, "\n") + 1; n > 24-chromeHeight {
			t.Errorf("%s: %d lines", name, n)
		}
	}
}

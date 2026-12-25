// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tablaunch

import (
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/launch"
)

func TestEnvOverlayCarriesOnlyTheLaunchsChanges(t *testing.T) {
	base := []string{"PATH=/bin", "HOME=/u", "OPENAI_API_KEY=shell-secret", "TERM_SESSION_ID=old"}
	env := []string{"PATH=/bin", "OPENAI_API_KEY=shell-secret", "TERM_SESSION_ID=old",
		"CLAUDE_CONFIG_DIR=/u/.swrm/work", "HOME=/u/profile"}
	got := envOverlay(base, env)
	want := append([]string{"CLAUDE_CONFIG_DIR=/u/.swrm/work", "HOME=/u/profile"}, unsetAllBut("CLAUDE_CONFIG_DIR")...)
	want = append(want, launch.AccountDropped[1:]...) // the token is launch-scoped already
	if !slices.Equal(got, want) {
		t.Errorf("envOverlay = %v, want %v", got, want)
	}
}

func TestEnvOverlayNamesWhatTheLaunchRemoves(t *testing.T) {
	base := []string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/u/.config/swrm/accounts/claude/work", "CLAUDE_CODE_OAUTH_TOKEN=t"}
	env := []string{"PATH=/bin", "WHO=x"}
	got := envOverlay(base, env)
	want := append([]string{"WHO=x", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"}, unsetAllBut("CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN")...)
	if !slices.Equal(got, want) {
		t.Errorf("envOverlay = %v, want %v", got, want)
	}
}

// The new tab's shell lacks the profile home swrm already holds, so it is exported.
func TestEnvOverlayCarriesAHomeSwrmAlreadyHas(t *testing.T) {
	base := []string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/u/.config/swrm/accounts/claude/work"}
	want := append([]string{"CLAUDE_CONFIG_DIR=/u/.config/swrm/accounts/claude/work"}, unsetAllBut("CLAUDE_CONFIG_DIR")...)
	want = append(want, launch.AccountDropped[1:]...) // the token is launch-scoped already
	if got := envOverlay(base, base); !slices.Equal(got, want) {
		t.Errorf("envOverlay = %v", got)
	}
}

// swrm started without the user's rc never saw an rc-exported token or
// profile home, yet the tab's shell has it: every launch-scoped name the
// launch lacks is unset there.
func TestEnvOverlayUnsetsLaunchScopedNamesSwrmNeverSaw(t *testing.T) {
	got := envOverlay([]string{"PATH=/bin"}, []string{"PATH=/bin", "XDG_DATA_HOME=/p/o", "XDG_STATE_HOME=/p/o/state"})
	want := append([]string{"XDG_DATA_HOME=/p/o", "XDG_STATE_HOME=/p/o/state"}, unsetAllBut("XDG_DATA_HOME", "XDG_STATE_HOME")...)
	if !slices.Equal(got, want) {
		t.Errorf("envOverlay = %v, want %v", got, want)
	}
	for _, name := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "CURSOR_API_KEY", "SWRM_TOKEN_ENV", "SWRM_VARIANT_ENV", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "SWRM_USER_HOME"} {
		if !slices.Contains(got, name) {
			t.Errorf("%s is not unset: %v", name, got)
		}
	}
}

// A key the tab's shell exports would be used instead of the account's login.
// A standard launch leaves it alone.
func TestEnvOverlayKeepsShellKeysOutOfAnAccount(t *testing.T) {
	keys := []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}
	for _, account := range []string{"CLAUDE_CONFIG_DIR=/u/work", "CLAUDE_CODE_OAUTH_TOKEN=t"} {
		got := envOverlay([]string{"PATH=/bin"}, []string{"PATH=/bin", account})
		if !slices.Contains(got, keys[0]) || !slices.Contains(got, keys[1]) {
			t.Errorf("%s: shell keys are not unset: %v", account, got)
		}
	}
	base := []string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/u/work"}
	if got := envOverlay(base, []string{"PATH=/bin"}); slices.Contains(got, keys[0]) || slices.Contains(got, keys[1]) {
		t.Errorf("standard launch unsets a shell key: %v", got)
	}
}

// unsetAllBut is the launch-scoped names, in order, minus the given ones.
func unsetAllBut(skip ...string) []string {
	var out []string
	for _, n := range launchScoped {
		if !slices.Contains(skip, n) {
			out = append(out, n)
		}
	}
	return out
}

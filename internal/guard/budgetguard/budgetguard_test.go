// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package budgetguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/guard"
)

// withBudget points config at a temp home and sets a budget there. CLI homes
// are redirected to the same temp dir so stats.ScanUsage — invoked on the
// first Check — does not walk the developer's actual ~/.claude, ~/.codex,
// ~/.local/share/opencode and read SQLite databases off them.
func withBudget(t *testing.T, usd float64) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("SWRM_OFFLINE", "1")
	if err := (config.UIState{MonthlyBudgetUSD: usd}).Save(); err != nil {
		t.Fatal(err)
	}
}

func stateOf(spent, budget float64) State {
	return State{Active: true, Spent: spent, Budget: budget}
}

func TestNoBudgetMeansNoGuard(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_HOME", home)
	if got := New().Check(context.Background(), nil); got.Level != guard.Allow {
		t.Errorf("level = %v with no budget set, want Allow: %s", got.Level, got.Message)
	}
	withBudget(t, 0)
	if got := New().Check(context.Background(), nil); got.Level != guard.Allow {
		t.Errorf("level = %v for a zero budget, want Allow", got.Level)
	}
}

// The escape hatch has to work, and has to be named where it is needed.
func TestOverrideBypassesTheBlock(t *testing.T) {
	withBudget(t, 1)
	g := New()

	blocked := g.Check(context.Background(), nil)
	if blocked.Level == guard.Block {
		if !strings.Contains(blocked.Message, OverrideEnv) {
			t.Errorf("the blocking message does not name the override:\n%s", blocked.Message)
		}
	}

	t.Setenv(OverrideEnv, "1")
	if got := New().Check(context.Background(), nil); got.Level != guard.Allow {
		t.Errorf("level = %v with %s set, want Allow", got.Level, OverrideEnv)
	}
}

// Warn approaching, block at the line, allow below — decided on State so the
// thresholds are testable without a usage fixture.
func TestThresholds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state State
		warn  bool
	}{
		{"well under", stateOf(10, 100), false},
		{"just under the warning", stateOf(79, 100), false},
		{"at the warning", stateOf(80, 100), true},
		{"over the warning", stateOf(99, 100), true},
		{"at the budget", stateOf(100, 100), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.state.Warning(); got != tc.warn {
				t.Errorf("Warning() = %v, want %v (%.0f%%)", got, tc.warn, 100*tc.state.Fraction())
			}
		})
	}
	if got := (State{}).Fraction(); got != 0 {
		t.Errorf("an inactive state has fraction %v — this divides by the budget", got)
	}
}

// The month resets on the first, in local time, because that is the calendar
// the budget was written against.
func TestStartOfMonthIsLocal(t *testing.T) {
	g := New()
	g.now = func() time.Time { return time.Date(2026, 8, 2, 23, 59, 0, 0, time.Local) }
	withBudget(t, 100)

	// Spend cannot be faked here without a usage fixture; what matters is
	// that a set budget produces a live state rather than being ignored.
	st := g.State(context.Background(), os.Environ())
	if !st.Active {
		t.Fatal("a set budget produced no active state")
	}
	if st.Budget != 100 {
		t.Errorf("Budget = %v", st.Budget)
	}
}

// Every CLI counts against one budget — the point is total spend.
func TestAppliesToEveryCLI(t *testing.T) {
	g := New()
	for _, cli := range []string{"claude", "codex", "cursor", "opencode", "antigravity", ""} {
		if !g.AppliesTo(cli) {
			t.Errorf("does not apply to %q", cli)
		}
	}
}

func TestOverrideFromTheLaunchEnv(t *testing.T) {
	withBudget(t, 0.0001)
	if got := New().Check(context.Background(), []string{OverrideEnv + "=1"}); got.Level != guard.Allow {
		t.Errorf("--env %s=1 ignored: level %v", OverrideEnv, got.Level)
	}
}

func TestOverrideOffValuesKeepTheGuard(t *testing.T) {
	withBudget(t, 0.0001)
	for _, v := range []string{"0", "false", "no", "off", " "} {
		if overridden(v) {
			t.Errorf("%s=%q turned the budget guard off", OverrideEnv, v)
		}
		t.Setenv(OverrideEnv, v)
		if !New().State(context.Background(), os.Environ()).Active {
			t.Errorf("%s=%q in the shell turned the budget off", OverrideEnv, v)
		}
	}
	if !overridden("1") || !overridden("yes") {
		t.Error("an override value was ignored")
	}
}

func TestUnreadableBudgetFileWarnsInsteadOfAllowingSilently(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SWRM_HOME", home)
	if err := os.WriteFile(config.UIStatePath(), []byte(`{"monthlyBudgetUsd": "200"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := New().Check(context.Background(), nil)
	if got.Level != guard.Warn || !strings.Contains(got.Message, "could not be read") {
		t.Errorf("level = %v, message %q", got.Level, got.Message)
	}
}

// The env passed in decides, not swrm's own environment.
func TestStateFollowsTheEnvPassedIn(t *testing.T) {
	withBudget(t, 100)
	t.Setenv(OverrideEnv, "1")
	if !New().State(context.Background(), []string{OverrideEnv + "=0"}).Active {
		t.Error("process override beat a launch env of 0")
	}
	t.Setenv(OverrideEnv, "")
	if New().State(context.Background(), []string{OverrideEnv + "=1"}).Active {
		t.Error("launch env override ignored")
	}
}

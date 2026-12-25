// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package budgetguard stops a launch once the month's spend has passed a
// budget the user set, and warns as it approaches.
package budgetguard

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/stats"
)

// OverrideEnv bypasses the block. A guard that can strand someone mid-task
// with no way through is worse than no guard, so the escape hatch is named
// on the line that blocks.
const OverrideEnv = "SWRM_NO_BUDGET"

// warnFraction is where the status line starts saying so — far enough ahead
// to change plans, late enough not to be noise.
const warnFraction = 0.8

type Guard struct {
	// now is injectable so the month boundary is testable.
	now func() time.Time
}

func New() *Guard { return &Guard{now: time.Now} }

// AppliesTo is every CLI: the budget is what swrm spends in total, not what
// any one tool spends.
func (g *Guard) AppliesTo(string) bool { return true }

// overridden is true for any value but the ones that read as "off".
func overridden(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

func (g *Guard) Check(ctx context.Context, env []string) guard.Result {
	if overridden(guard.Getenv(env, OverrideEnv)) {
		return guard.Result{Level: guard.Allow}
	}
	if _, err := config.ReadUIState(); err != nil {
		return guard.Result{Level: guard.Warn, Message: "swrm: the budget could not be read, so it is not enforced: " + err.Error()}
	}
	st := g.State(ctx, env)
	switch {
	case !st.Active:
		return guard.Result{Level: guard.Allow}
	case st.Spent >= st.Budget:
		return guard.Result{Level: guard.Block, Message: fmt.Sprintf(
			"budget reached: $%.2f of $%.2f this month.\n"+
				"Raise it in %s, or set %s=1 to launch anyway.",
			st.Spent, st.Budget, config.UIStatePath(), OverrideEnv)}
	case st.Fraction() >= warnFraction:
		return guard.Result{Level: guard.Warn, Message: fmt.Sprintf(
			"swrm: $%.2f of this month's $%.2f budget spent (%.0f%%)",
			st.Spent, st.Budget, 100*st.Fraction())}
	}
	return guard.Result{Level: guard.Allow}
}

// State is the month's spend against the budget. Exported so the UI can show
// the same numbers the guard decides on rather than computing its own.
type State struct {
	Active bool // a budget is set and spend could be read
	Spent  float64
	Budget float64
}

func (s State) Fraction() float64 {
	if s.Budget <= 0 {
		return 0
	}
	return s.Spent / s.Budget
}

// Warning reports whether the UI should surface the budget.
func (s State) Warning() bool { return s.Active && s.Fraction() >= warnFraction }

func (g *Guard) State(ctx context.Context, env []string) State {
	budget := config.LoadUIState().MonthlyBudgetUSD
	if budget <= 0 || overridden(guard.Getenv(env, OverrideEnv)) {
		return State{}
	}
	spent, err := stats.SpentSince(ctx, stats.StartOfMonth(g.now()))
	if err != nil {
		// Usage could not be read. Refusing to launch because the accountant
		// is unavailable would be the wrong call.
		return State{}
	}
	return State{Active: true, Spent: spent, Budget: budget}
}

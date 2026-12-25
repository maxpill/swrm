// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package guard

import (
	"context"
	"testing"
)

type stubGuard struct {
	cli     string
	level   Level
	message string
}

func (s stubGuard) AppliesTo(cliID string) bool { return s.cli == "" || s.cli == cliID }
func (s stubGuard) Check(_ context.Context, _ []string) Result {
	return Result{Level: s.level, Message: s.message}
}

func check(t *testing.T, cliID string, gs ...Guard) Result {
	t.Helper()
	t.Cleanup(Reset)
	for _, g := range gs {
		Register(g)
	}
	return CheckAll(context.Background(), cliID, nil)
}

func TestWorstSeverityWins(t *testing.T) {
	r := check(t, "x",
		stubGuard{cli: "x", level: Warn, message: "warn"},
		stubGuard{cli: "x", level: Allow, message: "ok"},
		stubGuard{cli: "x", level: Block, message: "stop"},
		stubGuard{cli: "x", level: Block, message: "also-stop"})
	if r.Level != Block || r.Message != "stop" {
		t.Fatalf("got %+v, want the first Block", r)
	}
}

func TestGuardOfAnotherCLIIsSkipped(t *testing.T) {
	if r := check(t, "x", stubGuard{cli: "y", level: Block, message: "y-block"}); r.Level != Allow {
		t.Fatalf("a guard that does not apply ran: %+v", r)
	}
}

func TestNoGuardsAllow(t *testing.T) {
	if r := check(t, "x"); r.Level != Allow {
		t.Fatalf("no guards should allow, got %+v", r)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/race"
)

func TestParseRaceArgs(t *testing.T) {
	o, err := parseRaceArgs([]string{"--fix the login bug", "claude", "--test", "go test ./...", "codex@work", "--base=main"})
	if err != nil || o.Task != "--fix the login bug" || o.Test != "go test ./..." || o.Base != "main" || !slices.Equal(o.Agents, []string{"claude", "codex@work"}) {
		t.Errorf("%+v, %v", o, err)
	}
	for _, args := range [][]string{{"task"}, {"task", "claude"}, {" ", "a", "b"}, {"t", "a", "b", "--test"}, {"t", "a", "b", "--base="}, {"t", "a", "b", "--x"}} {
		if _, err := parseRaceArgs(args); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
}

func TestRaceLineSaysWhatIsKnown(t *testing.T) {
	r := race.Race{Test: "x"}
	row := raceRow{Agent: race.Agent{Name: "claude"}, State: "done"}
	if got := raceLine(r, row); got != "claude\tdone\t-\t-\tno changes\tnot tested" {
		t.Errorf("%q", got)
	}
	row.Tested, row.Stale, row.Picked = &race.TestRun{OK: true}, true, true
	row.Changes = race.Changes{Files: 2, Added: 3, Removed: 1}
	row.Cost = 1.5
	if got := raceLine(r, row); got != "claude (picked)\tdone\t-\t$1.50\t2 files +3 −1\ttests pass (before its last change)" {
		t.Errorf("%q", got)
	}
}

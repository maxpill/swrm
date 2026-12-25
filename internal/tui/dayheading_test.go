// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"testing"
	"time"
)

// Europe's clocks go back on 2026-10-25, so that day is 25 hours long.
// Day headings compare calendar days, not 24-hour gaps.
func TestDayHeadingAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Skip(err)
	}
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })

	now := time.Date(2026, 10, 26, 9, 0, 0, 0, loc)
	if got := dayHeading(time.Date(2026, 10, 25, 23, 0, 0, 0, loc), now); got != "Yesterday" {
		t.Errorf("day after the change = %q, want Yesterday", got)
	}
	now = time.Date(2026, 3, 30, 9, 0, 0, 0, loc)
	if got := dayHeading(time.Date(2026, 3, 29, 12, 0, 0, 0, loc), now); got != "Yesterday" {
		t.Errorf("day after spring-forward = %q, want Yesterday", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"testing"
	"time"
)

func TestDailySeriesFillsGapsWithZero(t *testing.T) {
	got := dailySeries(map[string]float64{
		"2026-07-28": 1.5,
		"2026-07-31": 4.0, // 29th and 30th missing
	}, time.Time{})
	if len(got) != 4 {
		t.Fatalf("got %d days, want 4 (28→31 inclusive)", len(got))
	}
	want := []DayCost{
		{"2026-07-28", 1.5}, {"2026-07-29", 0}, {"2026-07-30", 0}, {"2026-07-31", 4.0},
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("day %d = %+v, want %+v", i, got[i], w)
		}
	}
}

// Gaps must be real zeroes, not omitted points — otherwise the sparkline's
// x-axis is uneven and a quiet week looks like a busy one.
func TestDailySeriesIsOldestFirstAndContiguous(t *testing.T) {
	got := dailySeries(map[string]float64{
		"2026-07-31": 4.0, "2026-07-28": 1.5, "2026-07-29": 2.0,
	}, time.Time{})
	prev, _ := time.Parse(time.DateOnly, got[0].Day)
	for _, d := range got[1:] {
		cur, err := time.Parse(time.DateOnly, d.Day)
		if err != nil {
			t.Fatalf("unparseable day %q", d.Day)
		}
		if gap := cur.Sub(prev); gap != 24*time.Hour {
			t.Errorf("gap of %v between %s and %s", gap, prev.Format(time.DateOnly), d.Day)
		}
		prev = cur
	}
}

func TestDailySeriesCapsAtWindow(t *testing.T) {
	daily := map[string]float64{}
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := range 100 {
		daily[start.AddDate(0, 0, i).Format(time.DateOnly)] = float64(i)
	}
	got := dailySeries(daily, time.Time{})
	if len(got) != dailyWindow {
		t.Fatalf("got %d days, want %d", len(got), dailyWindow)
	}
	// It must keep the newest window, not the oldest.
	last := start.AddDate(0, 0, 99).Format(time.DateOnly)
	if got[len(got)-1].Day != last {
		t.Errorf("series ends at %s, want %s", got[len(got)-1].Day, last)
	}
	if got[len(got)-1].Cost != 99 {
		t.Errorf("last cost = %v, want 99", got[len(got)-1].Cost)
	}
}

func TestDailySeriesEmpty(t *testing.T) {
	if got := dailySeries(nil, time.Time{}); got != nil {
		t.Errorf("got %v, want nil", got)
	}
	if got := dailySeries(map[string]float64{}, time.Time{}); got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

func TestDailySeriesSingleDay(t *testing.T) {
	got := dailySeries(map[string]float64{"2026-08-02": 7.5}, time.Time{})
	if len(got) != 1 || got[0].Cost != 7.5 {
		t.Errorf("got %+v", got)
	}
}

func TestByClientSumsAcrossModels(t *testing.T) {
	r := &Report{Entries: []Entry{
		{Client: "claude", Model: "opus", Input: 100, Output: 10, Cost: 1.5, MessageCount: 3},
		{Client: "claude", Model: "haiku", Input: 200, Output: 20, Cost: 0.5, MessageCount: 7},
		{Client: "codex", Model: "gpt-5", Input: 50, Output: 5, Cost: 0.25, MessageCount: 2},
	}}
	got := r.ByClient()
	if len(got) != 2 {
		t.Fatalf("got %d clients, want 2", len(got))
	}
	c := got["claude"]
	if c.Cost != 2.0 || c.Input != 300 || c.Output != 30 || c.MessageCount != 10 {
		t.Errorf("claude aggregate = %+v", c)
	}
	if got["codex"].Cost != 0.25 {
		t.Errorf("codex cost = %v", got["codex"].Cost)
	}
}

func TestByClientEmpty(t *testing.T) {
	if got := (&Report{}).ByClient(); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestRangeCutoff(t *testing.T) {
	now := time.Now()
	if got := rangeCutoff(""); !got.IsZero() {
		t.Errorf("empty range must have no cutoff, got %v", got)
	}

	today := rangeCutoff("today")
	if today.Hour() != 0 || today.Minute() != 0 || today.Day() != now.Day() {
		t.Errorf("today cutoff = %v, want midnight today", today)
	}

	week := rangeCutoff("week")
	if d := now.Sub(week); d < 6*24*time.Hour || d > 8*24*time.Hour {
		t.Errorf("week cutoff is %v ago, want ~7 days", d)
	}

	month := rangeCutoff("month")
	if month.Day() != 1 || month.Month() != now.Month() {
		t.Errorf("month cutoff = %v, want the 1st of this month", month)
	}
	if month.Hour() != 0 {
		t.Errorf("month cutoff is not midnight: %v", month)
	}
}

// A range boundary that drifts silently changes every number on the stats
// screen, so pin the inclusive/exclusive behaviour.
func TestRangeCutoffIsInclusiveOfToday(t *testing.T) {
	cutoff := rangeCutoff("today")
	noon := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 12, 0, 0, 0, time.Now().Location())
	if noon.Before(cutoff) {
		t.Error("a record from noon today would be excluded from --today")
	}
	yesterday := cutoff.Add(-time.Second)
	if !yesterday.Before(cutoff) {
		t.Error("a record from just before midnight would be included in --today")
	}
}

// Idle recent days are part of the trend; the series runs to today.
func TestDailySeriesEndsToday(t *testing.T) {
	now := time.Date(2026, 8, 5, 12, 0, 0, 0, time.Local)
	got := dailySeries(map[string]float64{"2026-08-02": 1}, now)
	if len(got) != 4 || got[len(got)-1] != (DayCost{"2026-08-05", 0}) {
		t.Errorf("got %+v", got)
	}
}

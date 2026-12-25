// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"time"
)

// CostBySession sums what each session cost, keyed by "cli/id" — the same
// key internal/session uses, so the browser can join the two without
// knowing anything about usage records.
//
// Sessions whose usage cannot be attributed are absent rather than zero: a
// CLI that keeps no local token counts is not a free CLI, and showing $0.00
// would say it was.
func CostBySession(ctx context.Context) (map[string]float64, error) {
	records, err := ScanUsage(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(records)/8)
	for _, r := range records {
		if r.Session == "" {
			continue
		}
		out[r.Session] += r.Cost
	}
	return out, nil
}

// SpentSince totals cost from a point in time, for the budget guard.
func SpentSince(ctx context.Context, since time.Time) (float64, error) {
	records, err := ScanUsage(ctx)
	if err != nil {
		return 0, err
	}
	var total float64
	for _, r := range records {
		if r.Time.Before(since) {
			continue
		}
		total += r.Cost
	}
	return total, nil
}

// StartOfMonth is the cutoff a monthly budget resets on, in local time —
// budgets are read by a person looking at a calendar.
func StartOfMonth(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package stats aggregates cross-CLI usage from each CLI's own local data
// (no external dependency) and computes per-session cost.
package stats

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/pricing"
)

type Entry struct {
	Client       string  `json:"client"`
	Model        string  `json:"model"`
	Input        int64   `json:"input"`
	Output       int64   `json:"output"`
	CacheRead    int64   `json:"cacheRead"`
	CacheWrite   int64   `json:"cacheWrite"`
	MessageCount int     `json:"messageCount"`
	Cost         float64 `json:"cost"`
	// Estimated is true when some of Cost was priced from a model family
	// because the price table has no entry for the model.
	Estimated bool `json:"estimated,omitempty"`
}

// DayCost is one day's total spend, for the trend sparkline.
type DayCost struct {
	Day  string  `json:"day"` // YYYY-MM-DD
	Cost float64 `json:"cost"`
}

type Report struct {
	Entries   []Entry   `json:"entries"`
	Daily     []DayCost `json:"daily,omitempty"` // oldest first
	FetchedAt time.Time `json:"fetchedAt"`
	Range     string    `json:"range"` // "", "week", "month", "today"
}

// dailyWindow bounds the sparkline. Records older than this are still
// summed into the totals, just not plotted.
const dailyWindow = 30

const reportTTL = 60 * time.Second

func reportPath(rng string) string {
	name := "report.json"
	if rng != "" {
		name = "report-" + rng + ".json"
	}
	return filepath.Join(config.CacheDir(), name)
}

// Cached returns the last report if fresh enough (ok=false → call Fetch).
func Cached(rng string) (*Report, bool) {
	data, err := os.ReadFile(reportPath(rng))
	if err != nil {
		return nil, false
	}
	var r Report
	if json.Unmarshal(data, &r) != nil {
		return nil, false
	}
	return &r, time.Since(r.FetchedAt) < reportTTL
}

// Fetch scans local usage data (incrementally cached per file) and
// aggregates it. Never runs on a UI paint path.
func Fetch(ctx context.Context, rng string) (*Report, error) {
	records, err := ScanUsage(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cutoff := rangeCutoff(rng)
	agg := map[string]*Entry{}
	daily := map[string]float64{}
	for _, rec := range records {
		if !cutoff.IsZero() && rec.Time.Before(cutoff) {
			continue
		}
		if !rec.Time.IsZero() {
			// Local, like the range cutoffs — RFC3339 timestamps parse as UTC.
			daily[rec.Time.Local().Format(time.DateOnly)] += rec.Cost
		}
		model := canonicalModel(rec.Model)
		key := rec.Client + "\x00" + model
		e := agg[key]
		if e == nil {
			e = &Entry{Client: rec.Client, Model: model}
			agg[key] = e
		}
		e.Input += rec.Input
		e.Output += rec.Output
		e.CacheRead += rec.CacheRead
		e.CacheWrite += rec.CacheWrite
		e.MessageCount += rec.Messages
		e.Cost += rec.Cost
		e.Estimated = e.Estimated || rec.Estimated
	}
	r := &Report{Entries: []Entry{}, FetchedAt: time.Now(), Range: rng}
	for _, e := range agg {
		r.Entries = append(r.Entries, *e)
	}
	sort.Slice(r.Entries, func(i, j int) bool { return r.Entries[i].Cost > r.Entries[j].Cost })
	r.Daily = dailySeries(daily, now)

	if data, err := json.Marshal(r); err == nil {
		_ = os.MkdirAll(config.CacheDir(), 0o755)
		_ = config.WriteFileAtomic(reportPath(rng), data, 0o644)
	}
	return r, nil
}

// bedrockVersion is the "-v1" / "-v1:0" suffix Bedrock appends to model ids.
var bedrockVersion = regexp.MustCompile(`-v\d+(:\d+)?$`)

// canonicalModel folds provider-prefixed aliases of one model
// ("global.anthropic.claude-sonnet-4-6", "anthropic/claude-sonnet-4-6")
// into one name, so the by-model list does not split a model's spend.
func canonicalModel(m string) string {
	return bedrockVersion.ReplaceAllString(pricing.Normalize(m), "")
}

// dailySeries turns the day→cost map into the dailyWindow days ending today,
// oldest first, with gaps filled as zero so the sparkline's x-axis is even
// and idle recent days show as idle.
func dailySeries(daily map[string]float64, now time.Time) []DayCost {
	if len(daily) == 0 {
		return nil
	}
	days := make([]string, 0, len(daily))
	for d := range daily {
		days = append(days, d)
	}
	sort.Strings(days)

	last, err := time.Parse(time.DateOnly, max(days[len(days)-1], now.Format(time.DateOnly)))
	if err != nil {
		return nil
	}
	first, err := time.Parse(time.DateOnly, days[0])
	if err != nil {
		return nil
	}
	if span := last.AddDate(0, 0, -(dailyWindow - 1)); span.After(first) {
		first = span
	}

	var out []DayCost
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		key := d.Format(time.DateOnly)
		out = append(out, DayCost{Day: key, Cost: daily[key]})
	}
	return out
}

func rangeCutoff(rng string) time.Time {
	now := time.Now()
	switch rng {
	case "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	case "week":
		return now.AddDate(0, 0, -7)
	case "month":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	}
	return time.Time{}
}

// ByClient sums a report's entries per client.
func (r *Report) ByClient() map[string]Entry {
	out := map[string]Entry{}
	for _, e := range r.Entries {
		agg := out[e.Client]
		agg.Client = e.Client
		agg.Input += e.Input
		agg.Output += e.Output
		agg.CacheRead += e.CacheRead
		agg.CacheWrite += e.CacheWrite
		agg.MessageCount += e.MessageCount
		agg.Cost += e.Cost
		agg.Estimated = agg.Estimated || e.Estimated
		out[e.Client] = agg
	}
	return out
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/pricing"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPriceBillsOneHourCacheWritesAtTheirRate(t *testing.T) {
	seedPrices(t, map[string]pricing.Rates{
		"a": {CacheWrite: 1e-6, CacheWrite1h: 3e-6},
		"b": {CacheWrite: 1e-6},
	})
	pc := pricer{}
	if got := pc.price(Record{Model: "a", CacheWrite: 300, CacheWrite1h: 100}); !approx(got, 200e-6+300e-6) {
		t.Errorf("table 1h rate: cost = %v", got)
	}
	if got := pc.price(Record{Model: "b", CacheWrite: 100, CacheWrite1h: 100}); !approx(got, 160e-6) {
		t.Errorf("derived 1h rate: cost = %v, want 1.6× the 5m rate", got)
	}
}

func TestFetchMergesProviderAliasesOfOneModel(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		claudeLine("r1", "claude-sonnet-4-6", 10, 1)+"\n"+
			claudeLine("r2", "global.anthropic.claude-sonnet-4-6-v1", 10, 1)+"\n"+
			claudeLine("r3", "anthropic/claude-sonnet-4-6", 10, 1)+"\n")
	r, err := Fetch(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 1 || r.Entries[0].Model != "claude-sonnet-4-6" || r.Entries[0].MessageCount != 3 {
		t.Errorf("entries = %+v", r.Entries)
	}
}

func TestFamilyFallbackPricesAreMarkedEstimated(t *testing.T) {
	seedPrices(t, map[string]pricing.Rates{"known": {Input: 1e-6, Output: 1e-6}})
	pc := pricer{}
	if _, est := pc.priceEstimate(Record{Model: "known", Input: 10}); est {
		t.Error("a table price was marked estimated")
	}
	c, est := pc.priceEstimate(Record{Model: "codex-auto-review", Input: 10})
	if !est || c <= 0 {
		t.Errorf("fallback price %v estimated=%v, want an estimate", c, est)
	}
	rep := &Report{Entries: []Entry{{Client: "codex", Cost: 1, Estimated: true}, {Client: "codex", Cost: 2}}}
	if got := rep.ByClient()["codex"]; got.Cost != 3 || !got.Estimated {
		t.Errorf("client total = %+v", got)
	}
}

func (pc pricer) price(r Record) float64 {
	c, _ := pc.priceEstimate(r)
	return c
}

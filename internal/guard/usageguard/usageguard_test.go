// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package usageguard

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/guard"
)

func writeCache(t *testing.T, dir string, pct int, credits bool) string {
	t.Helper()
	path := filepath.Join(dir, "usage-guard.json")
	data, _ := json.Marshal(map[string]any{
		"ts": time.Now().Unix(), "pct": pct, "credits": credits,
	})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newTestGuard(cachePath string) *Guard {
	return &Guard{
		CachePath:  cachePath,
		MaxPct:     100,
		WarnPct:    90,
		StaleAfter: time.Hour,
	}
}

func TestNoCacheIsNoop(t *testing.T) {
	g := newTestGuard(filepath.Join(t.TempDir(), "missing.json"))
	if r := g.Check(context.Background(), nil); r.Level != guard.Allow {
		t.Errorf("want Allow without cache, got %v", r)
	}
}

func TestThresholds(t *testing.T) {
	cases := []struct {
		pct     int
		credits bool
		want    guard.Level
	}{
		{50, false, guard.Allow},
		{92, false, guard.Warn},
		{100, false, guard.Block},
		{50, true, guard.Block},
	}
	for _, c := range cases {
		dir := t.TempDir()
		g := newTestGuard(writeCache(t, dir, c.pct, c.credits))
		if r := g.Check(context.Background(), nil); r.Level != c.want {
			t.Errorf("pct=%d credits=%v: got %v, want %v", c.pct, c.credits, r.Level, c.want)
		}
	}
}

func TestEnvOverride(t *testing.T) {
	dir := t.TempDir()
	g := newTestGuard(writeCache(t, dir, 100, true))
	t.Setenv("SWRM_USAGE_GUARD", "0")
	if r := g.Check(context.Background(), nil); r.Level != guard.Allow {
		t.Errorf("override ignored: %v", r)
	}
}

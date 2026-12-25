// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package usageguard blocks launching Claude Code when the plan allocation
// is exhausted and a new session would bill pay-as-you-go usage credits.
//
// It reads the JSON cache maintained by the user's usage-guard hook
// (~/.claude/usage-guard.json: {ts, pct, credits}) and refreshes it via the
// hook script when stale. Without the cache file the guard is a no-op, so
// it costs nothing for users who don't have the hook.
package usageguard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/guard"
)

type Guard struct {
	// CachePath and RefreshScript override the locations derived from the
	// launch env's CLAUDE_CONFIG_DIR (else ~/.claude).
	CachePath     string
	RefreshScript string
	MaxPct        int // block threshold, default 100
	WarnPct       int // warn threshold, default 90
	StaleAfter    time.Duration
}

func New() *Guard {
	g := &Guard{
		MaxPct:     100,
		WarnPct:    90,
		StaleAfter: 2 * time.Minute,
	}
	return g
}

// thresholds reads the block/warn percentages from env, keeping the defaults
// on bad input; problem then says so.
func (g *Guard) thresholds(env []string) (maxPct, warnPct int, problem string) {
	maxPct, warnPct = g.MaxPct, g.WarnPct
	m, w := maxPct, warnPct
	if v, err := strconv.Atoi(guard.Getenv(env, "SWRM_USAGE_GUARD_MAX")); err == nil {
		m = v
	}
	if v, err := strconv.Atoi(guard.Getenv(env, "SWRM_USAGE_GUARD_WARN")); err == nil {
		w = v
	}
	if m <= 0 || w <= 0 || w > m {
		return maxPct, warnPct, fmt.Sprintf("swrm: ignoring SWRM_USAGE_GUARD_MAX/WARN (%d/%d): need 0 < WARN <= MAX; using %d/%d",
			m, w, maxPct, warnPct)
	}
	return m, w, ""
}

func (g *Guard) AppliesTo(cliID string) bool { return cliID == "claude" }

type cacheFile struct {
	TS      int64 `json:"ts"`
	Pct     int   `json:"pct"`
	Credits bool  `json:"credits"`
}

// paths returns the cache and refresh script of the account env launches.
func (g *Guard) paths(env []string) (cache, script string) {
	dir := guard.Getenv(env, "CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, _ := config.UserHome()
		dir = filepath.Join(home, ".claude")
	}
	cache, script = filepath.Join(dir, "usage-guard.json"), filepath.Join(dir, "hooks", "usage-guard.sh")
	if g.CachePath != "" {
		cache = g.CachePath
	}
	if g.RefreshScript != "" {
		script = g.RefreshScript
	}
	return cache, script
}

func (g *Guard) Check(ctx context.Context, env []string) guard.Result {
	if guard.Getenv(env, "SWRM_USAGE_GUARD") == "0" || guard.Getenv(env, "CC_USAGE_GUARD") == "0" {
		return guard.Result{Level: guard.Allow}
	}
	if offAnthropic(guard.Getenv(env, "ANTHROPIC_BASE_URL")) {
		return guard.Result{Level: guard.Allow} // a provider preset never spends the plan
	}
	cachePath, script := g.paths(env)
	c, ok := read(cachePath)
	if !ok {
		return guard.Result{Level: guard.Allow} // no hook installed — no-op
	}
	if g.stale(c) {
		refresh(ctx, script, env)
		fresh, ok := read(cachePath)
		if !ok || g.stale(fresh) {
			return guard.Result{Level: guard.Allow} // an old 100% says nothing about now
		}
		c = fresh
	}
	maxPct, warnPct, problem := g.thresholds(env)
	var r guard.Result
	switch {
	case c.Credits || c.Pct >= maxPct:
		r = guard.Result{
			Level: guard.Block,
			Message: fmt.Sprintf(
				"usage-guard: plan allocation at %d%% — a new session would bill usage credits.\n"+
					"             override with: SWRM_USAGE_GUARD=0 swrm claude", c.Pct),
		}
	case c.Pct >= warnPct:
		r = guard.Result{
			Level:   guard.Warn,
			Message: fmt.Sprintf("usage-guard: plan allocation at %d%% — credits start at %d%%.", c.Pct, maxPct),
		}
	}
	if problem != "" {
		r.Level = max(r.Level, guard.Warn)
		r.Message = strings.TrimPrefix(r.Message+"\n"+problem, "\n")
	}
	return r
}

// offAnthropic reports whether a base URL sends Claude Code to another
// provider. Unset or unparsable is Anthropic: the guard stays on.
func offAnthropic(base string) bool {
	if base == "" {
		return false
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "anthropic.com" && !strings.HasSuffix(host, ".anthropic.com")
}

func (g *Guard) stale(c cacheFile) bool {
	return time.Since(time.Unix(c.TS, 0)) > g.StaleAfter
}

func read(path string) (cacheFile, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheFile{}, false
	}
	var c cacheFile
	if json.Unmarshal(data, &c) != nil {
		return cacheFile{}, false
	}
	return c, true
}

func refresh(ctx context.Context, script string, env []string) {
	st, err := os.Stat(script)
	if err != nil || st.Mode()&0o111 == 0 {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(rctx, script, "refresh")
	cmd.Env = env
	_ = cmd.Run()
}

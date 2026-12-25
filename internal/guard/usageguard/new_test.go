// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package usageguard

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/guard"
)

// The launch env, not the shell, says which account is about to be spent: a
// profile's CLAUDE_CONFIG_DIR has its own cache.
func TestCheckReadsTheCacheOfTheLaunchEnv(t *testing.T) {
	shell, profile := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", shell)
	writeCache(t, shell, 10, false)
	writeCache(t, profile, 100, true)
	g := New()
	if r := g.Check(context.Background(), []string{"CLAUDE_CONFIG_DIR=" + profile}); r.Level != guard.Block {
		t.Errorf("profile at 100%% not judged: %+v", r)
	}
	if r := g.Check(context.Background(), []string{"CLAUDE_CONFIG_DIR=" + shell}); r.Level != guard.Allow {
		t.Errorf("shell account at 10%% blocked: %+v", r)
	}
}

func TestCheckFallsBackToHomeClaude(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCache(t, filepath.Join(home, ".claude"), 100, false)
	if r := New().Check(context.Background(), []string{"PATH=/bin"}); r.Level != guard.Block {
		t.Errorf("default ~/.claude cache ignored: %+v", r)
	}
}

func TestEnvOverrideComesFromTheLaunchEnv(t *testing.T) {
	dir := t.TempDir()
	writeCache(t, dir, 100, true)
	env := []string{"CLAUDE_CONFIG_DIR=" + dir, "SWRM_USAGE_GUARD=0"}
	if r := New().Check(context.Background(), env); r.Level != guard.Allow {
		t.Errorf("--env SWRM_USAGE_GUARD=0 ignored: %+v", r)
	}
}

// A reading that is still old after the refresh attempt says nothing about the
// account now; blocking on it strands someone on a 100% from last week.
func TestStaleReadingAfterFailedRefreshAllows(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "usage-guard.json")
	old, _ := json.Marshal(map[string]any{"ts": 1, "pct": 100, "credits": true})
	if err := os.WriteFile(cache, old, 0o600); err != nil {
		t.Fatal(err)
	}
	g := &Guard{MaxPct: 100, WarnPct: 90, StaleAfter: time.Minute}
	if r := g.Check(context.Background(), []string{"CLAUDE_CONFIG_DIR=" + dir}); r.Level != guard.Allow {
		t.Errorf("stale 100%% blocked: %+v", r)
	}
}

func TestNewThresholdEnv(t *testing.T) {
	cases := []struct {
		max, warn string
		wantMax   int
		wantWarn  int
	}{
		{"", "", 100, 90},
		{"95", "80", 95, 80},
		{"0", "", 100, 90},
		{"-5", "", 100, 90},
		{"", "0", 100, 90},
		{"50", "60", 100, 90},
		{"80", "", 100, 90},
	}
	for _, c := range cases {
		gotMax, gotWarn, _ := New().thresholds([]string{"SWRM_USAGE_GUARD_MAX=" + c.max, "SWRM_USAGE_GUARD_WARN=" + c.warn})
		if gotMax != c.wantMax || gotWarn != c.wantWarn {
			t.Errorf("max=%q warn=%q: got %d/%d, want %d/%d", c.max, c.warn, gotMax, gotWarn, c.wantMax, c.wantWarn)
		}
	}
}

// Check runs inside the TUI's tab launch, where a line on stderr lands over the
// frame; a bad threshold is said in the result instead.
func TestBadThresholdsAreReportedInTheResultNotOnStderr(t *testing.T) {
	dir := t.TempDir()
	writeCache(t, dir, 10, false)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	res := New().Check(context.Background(), []string{"CLAUDE_CONFIG_DIR=" + dir, "SWRM_USAGE_GUARD_MAX=80"})
	os.Stderr = saved
	_ = w.Close()
	written, _ := io.ReadAll(r)
	if len(written) > 0 {
		t.Errorf("Check wrote to stderr: %q", written)
	}
	if res.Level != guard.Warn || !strings.Contains(res.Message, "SWRM_USAGE_GUARD_MAX") {
		t.Errorf("result = %+v, want a warning naming the ignored setting", res)
	}
}

func TestRefreshRunsScriptAndUpdatesCache(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "usage-guard.json")
	script := filepath.Join(dir, "refresh.sh")
	body := "#!/bin/sh\n[ \"$1\" = refresh ] || exit 1\nprintf '{\"ts\":%d,\"pct\":97,\"credits\":false}' $(date +%s) > " + cache + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal(map[string]any{"ts": 1, "pct": 10, "credits": false})
	if err := os.WriteFile(cache, old, 0o600); err != nil {
		t.Fatal(err)
	}
	g := &Guard{CachePath: cache, RefreshScript: script, MaxPct: 100, WarnPct: 90, StaleAfter: time.Minute}
	if r := g.Check(context.Background(), nil); r.Level != guard.Warn {
		t.Errorf("want Warn from refreshed 97%%, got %+v", r)
	}
}

func TestRefreshSkipsNonExecutableScript(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "refresh.sh")
	body := "#!/bin/sh\ntouch " + filepath.Join(dir, "ran") + "\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	refresh(context.Background(), script, nil)
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Error("non-executable script was run")
	}
}

// A provider preset launches claude against another API: the Claude plan is
// not spent, so an exhausted plan is no reason to refuse it.
func TestProviderPresetIsNotJudgedByThePlan(t *testing.T) {
	dir := t.TempDir()
	writeCache(t, dir, 100, true)
	for base, want := range map[string]guard.Level{
		"https://api.minimax.io/anthropic": guard.Allow,
		"https://api.anthropic.com":        guard.Block,
		"":                                 guard.Block,
	} {
		env := []string{"CLAUDE_CONFIG_DIR=" + dir, "ANTHROPIC_BASE_URL=" + base}
		if r := New().Check(context.Background(), env); r.Level != want {
			t.Errorf("base %q: level %v, want %v", base, r.Level, want)
		}
	}
}

// Thresholds come from the launch env, not swrm's own environment.
func TestCheckReadsThresholdsFromLaunchEnv(t *testing.T) {
	dir := t.TempDir()
	writeCache(t, dir, 60, false)
	t.Setenv("SWRM_USAGE_GUARD_MAX", "")
	g := New()
	env := []string{"CLAUDE_CONFIG_DIR=" + dir, "SWRM_USAGE_GUARD_MAX=50", "SWRM_USAGE_GUARD_WARN=40"}
	if r := g.Check(context.Background(), env); r.Level != guard.Block {
		t.Errorf("launch env threshold ignored: %+v", r)
	}
}

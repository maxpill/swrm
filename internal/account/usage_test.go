// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
)

// Probing Claude for plan utilization runs `claude -p /usage`; it must pass --no-session-persistence or every probe writes a transcript.
// The failure is silent, so the test asserts the flag in the source rather than running Claude.
func TestUsageProbeDoesNotPersistASession(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "usage.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	var found, checked bool
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "CommandContext" {
			return true
		}
		var args []string
		for _, a := range call.Args {
			lit, ok := a.(*ast.BasicLit)
			if ok && lit.Kind == token.STRING {
				args = append(args, strings.Trim(lit.Value, `"`))
			}
		}
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "/usage") {
			return true
		}
		found = true
		if strings.Contains(joined, "--no-session-persistence") {
			checked = true
		}
		return true
	})

	if !found {
		t.Skip("no /usage probe in this build")
	}
	if !checked {
		t.Error("the /usage probe is missing --no-session-persistence, so every " +
			"quota check writes a session transcript into the user's history")
	}
}

func TestClaudeUsageReadsEveryWindow(t *testing.T) {
	warsaw, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, warsaw)
	u := parseClaudeUsage(strings.Join([]string{
		"You are currently using your subscription to power your Claude Code usage",
		"",
		"Current session: 42% used · resets 1:40pm (Europe/Warsaw)",
		"Current week (all models): 59% used · resets Jan 2 at 2am (Europe/Warsaw)",
		"Current week (Opus): 91% used · resets sometime",
		"",
		"What's contributing to your usage?",
		"  97%  Start fresh when you switch tasks · run /clear",
	}, "\n"), now)
	want := []Window{
		{Name: "session", Pct: 42, ResetsAt: time.Date(2026, 12, 30, 13, 40, 0, 0, warsaw)},
		{Name: "week", Pct: 59, ResetsAt: time.Date(2027, 1, 2, 2, 0, 0, 0, warsaw)},
		{Name: "week (Opus)", Pct: 91, Reset: "sometime"},
	}
	if len(u.Windows) != len(want) {
		t.Fatalf("windows = %+v", u.Windows)
	}
	for i, w := range want {
		got := u.Windows[i]
		if got.Name != w.Name || got.Pct != w.Pct || got.Reset != w.Reset || !got.ResetsAt.Equal(w.ResetsAt) {
			t.Errorf("window %d = %+v, want %+v", i, got, w)
		}
	}
	if w, ok := u.Tightest(now); !ok || w.Pct != 91 {
		t.Errorf("tightest = %+v", w)
	}
	for i, want := range []string{"13:40", "Sat 02:00", "sometime"} {
		if got := u.Windows[i].Resets(now); got != want {
			t.Errorf("window %d resets %q, want %q", i, got, want)
		}
	}
}

// A build whose /usage wording swrm does not know still says how full the plan
// is, and Stats still shows what it said.
func TestClaudeUsageFallsBackToTheHighestPercentage(t *testing.T) {
	now := time.Now()
	u := parseClaudeUsage("new wording 12% here\nand 80% there\nWhat's contributing\n 99% tip", now)
	if w, ok := u.Tightest(now); !ok || w.Pct != 80 || !strings.Contains(u.Note, "new wording") {
		t.Errorf("usage = %+v", u)
	}
	if u := parseClaudeUsage("You are not signed in", now); u.Known() || u.Note == "" {
		t.Errorf("no percentage at all: %+v", u)
	}
}

func TestCacheKeyFollowsTheLoginNotTheName(t *testing.T) {
	a := variant.Variant{CLI: "claude", Name: "work", Home: "/h", Env: []string{"K=secret-value"}}
	renamed, moved := a, a
	renamed.Name, moved.Home = "job", "/other"
	if cacheKey(&a) != cacheKey(&renamed) || cacheKey(&a) == cacheKey(&moved) {
		t.Errorf("keys %s %s %s", cacheKey(&a), cacheKey(&renamed), cacheKey(&moved))
	}
	if strings.Contains(cacheKey(&a), "secret") {
		t.Error("a literal env value reached the cache key")
	}
}

// Inside a claude@work session the standard account is still probed in
// ~/.claude, because the launch env drops the inherited profile home; its
// readings must be stored under the key used outside the session.
func TestCacheKeyFollowsTheHomeTheProbeRunsIn(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	std := variant.StandardBlueprint("claude")
	outside := cacheKey(&std)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(config.Home(), "accounts", "claude", "work"))
	if got := cacheKey(&std); got != outside {
		t.Errorf("inside a profile session the standard key is %s, want %s", got, outside)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if cacheKey(&std) == outside {
		t.Error("a home of the user's own in CLAUDE_CONFIG_DIR kept the default home's key")
	}
}

func TestNonClaudeProbesReportUnknownAndUseTheProfileHome(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()
	for _, cli := range []string{"codex", "antigravity", "opencode"} {
		home := t.TempDir()
		u := UsageFor(ctx, &variant.Variant{CLI: cli, Name: "u-" + cli, Home: home}, false)
		if u.Known() || !strings.HasPrefix(u.Note, "Model: default") {
			t.Errorf("%s usage = %+v, want only a note that names no model", cli, u)
		}
	}
	codexHome := t.TempDir()
	_ = probeCodexUsage(ctx, &variant.Variant{CLI: "codex", Name: "c", Home: codexHome})
	if _, err := os.Stat(filepath.Join(codexHome, "state_5.sqlite")); !os.IsNotExist(err) {
		t.Errorf("probe created the codex state db: %v", err)
	}
	agHome := t.TempDir()
	_ = os.MkdirAll(filepath.Join(agHome, ".gemini", "antigravity-cli"), 0o700)
	_ = os.WriteFile(filepath.Join(agHome, ".gemini", "antigravity-cli", "settings.json"), []byte(`{"model":"profile-model"}`), 0o600)
	if u := probeAntigravityUsage(&variant.Variant{CLI: "antigravity", Name: "a", Home: agHome}); !strings.Contains(u.Note, "profile-model") {
		t.Errorf("antigravity probe ignored the profile home: %q", u.Note)
	}
}

// A probe must not wait on a background child that holds the CLI's stdout.
func TestUsageProbeDoesNotWaitOnAChildHoldingStdout(t *testing.T) {
	bin := t.TempDir()
	for name, out := range map[string]string{"claude": "Current session: 42% used", "opencode": "Sessions 7"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nsleep 20 &\necho '"+out+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	start := time.Now()
	if u := probeClaudeUsage(t.Context(), &variant.Variant{CLI: "claude", Name: "w", Home: t.TempDir()}); len(u.Windows) != 1 || u.Windows[0].Pct != 42 {
		t.Errorf("claude usage = %+v", u)
	}
	if u := probeOpenCodeUsage(t.Context(), &variant.Variant{CLI: "opencode", Name: "o", Home: t.TempDir()}); !strings.Contains(u.Note, "7 sessions") {
		t.Errorf("opencode usage = %+v", u)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("probes took %s", d)
	}
}

// The vendor installers put opencode in ~/.local/bin, which the adapter finds
// whether or not it is on PATH; so must the probe.
func TestOpenCodeProbeFindsTheBinaryTheAdapterFinds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.UserHomeEnv, "")
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()+":/usr/bin:/bin")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte("#!/bin/sh\necho 'Sessions 7'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if u := probeOpenCodeUsage(t.Context(), &variant.Variant{CLI: "opencode", Name: "o", Home: t.TempDir()}); !strings.Contains(u.Note, "7 sessions") {
		t.Errorf("opencode usage = %+v, want the binary in ~/.local/bin asked", u)
	}
}

// Without a binary the probe counts sessions where the launch would keep them.
func TestOpenCodeProbeCountsSessionsInTheLaunchEnvDataHome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	dir := filepath.Join(data, "opencode", "storage", "session", "p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ses_1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	std := variant.StandardBlueprint("opencode")
	if u := probeOpenCodeUsage(t.Context(), &std); !strings.Contains(u.Note, "1 sessions") {
		t.Errorf("opencode usage = %+v, want the session under XDG_DATA_HOME counted", u)
	}
}

func TestFailedProbeKeepsTheLastReading(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	v := &variant.Variant{CLI: "claude", Name: "failing", Home: t.TempDir()}
	seen := Usage{Windows: []Window{{Name: "week", Pct: 100}}, CheckedAt: time.Now().Add(-time.Hour).Truncate(time.Second)}
	usageFile.edit(func(m map[string]Usage) { m[cacheKey(v)] = seen })

	if u := UsageFor(t.Context(), v, true); !u.Known() || u.Windows[0].Pct != 100 {
		t.Errorf("usage after a failed probe = %+v, want the last reading", u)
	}
	got, ok := CachedUsage(v)
	if !ok || !got.Known() || !got.CheckedAt.Equal(seen.CheckedAt) {
		t.Errorf("cache after a failed probe = %+v, want it untouched", got)
	}

	other := &variant.Variant{CLI: "claude", Name: "never-read", Home: t.TempDir()}
	if u := UsageFor(t.Context(), other, true); u.Known() {
		t.Errorf("usage = %+v, want unknown", u)
	}
	if _, ok := CachedUsage(other); ok {
		t.Error("a failed probe was cached")
	}
}

func TestCodexLimitsStopAtRolloutsOlderThanTheLongestWindow(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		return p
	}
	limits := `{"timestamp":"2020-01-01T00:00:00Z","payload":{"rate_limits":{"primary":{"used_percent":50,"window_minutes":300,"resets_at":1}}}}` + "\n"
	none := write("rollout-none.jsonl", `{"timestamp":"2020-01-01T00:00:00Z","payload":{}}`+"\n", 8*24*time.Hour)
	old := write("rollout-old.jsonl", limits, 9*24*time.Hour)
	if u := codexLimits(t.Context(), []string{none, old}); u.Known() {
		t.Errorf("limits = %+v, want none: only the newest rollout past the longest window is read", u)
	}
	idle := write("rollout-idle.jsonl", limits, 8*24*time.Hour)
	if u := codexLimits(t.Context(), []string{idle, old}); !u.Known() {
		t.Error("an account idle past the longest window lost its reading; it should still read (as 0 %)")
	}
	// A session opened a minute ago has no token_count yet; the last real one is 9 days old.
	fresh := write("rollout-fresh.jsonl", `{"timestamp":"2020-01-01T00:00:00Z","payload":{}}`+"\n", time.Minute)
	u := codexLimits(t.Context(), []string{fresh, old})
	if w, ok := u.Tightest(time.Now()); !ok || w.Used(time.Now()) != 0 {
		t.Errorf("limits = %+v, want the old reading, at 0 %% past its reset", u)
	}
}

// CachedUsage is the last known reading, without running anything.
func CachedUsage(v *variant.Variant) (Usage, bool) {
	u, ok := usageFile.load()[cacheKey(v)]
	return u, ok && !v.IsPreset()
}

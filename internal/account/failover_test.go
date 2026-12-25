// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/variant"
)

// fakeClaude answers `claude -p /usage` with the number in the launched home's
// pct file, or nothing a percentage can be read from; probed lists the homes asked.
func fakeClaude(t *testing.T) (probed func() []string) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := "#!/bin/sh\nbasename \"$CLAUDE_CONFIG_DIR\" >> '" + log + "'\n" +
		"[ -f \"$CLAUDE_CONFIG_DIR/pct\" ] && echo \"Current session: $(cat \"$CLAUDE_CONFIG_DIR/pct\")% used\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return func() []string {
		data, _ := os.ReadFile(log)
		return strings.Fields(string(data))
	}
}

// plan is a claude account whose /usage reports pct; an empty pct is unknown.
func plan(t *testing.T, name, pct string, failover ...string) variant.Variant {
	t.Helper()
	home := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if pct != "" {
		if err := os.WriteFile(filepath.Join(home, "pct"), []byte(pct), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return variant.Variant{CLI: "claude", Name: name, Home: home, Failover: failover}
}

// Failover asks each account it decides about rather than trusting a cached reading.
func TestFailoverPicksTheFirstAccountWithPlanLeft(t *testing.T) {
	preset := variant.Variant{CLI: "claude", Name: "glm", Env: []string{"ANTHROPIC_BASE_URL=https://example.com"}}
	for _, tc := range []struct {
		name     string
		explicit bool
		variants []variant.Variant // the first is launched
		want     string
		probed   string
	}{
		{"declared order, not store order", false, []variant.Variant{
			plan(t, "work", "100", "second", "third"), plan(t, "third", "5"), plan(t, "second", "5")}, "second", "work second"},
		{"an exhausted fallback is passed over", false, []variant.Variant{
			plan(t, "work", "100", "second", "third"), plan(t, "second", "100"), plan(t, "third", "99")}, "third", "work second third"},
		{"nowhere to go", false, []variant.Variant{
			plan(t, "work", "100", "second"), plan(t, "second", "100")}, "work", "work second"},
		{"plan left", false, []variant.Variant{plan(t, "work", "99", "second"), plan(t, "second", "5")}, "work", "work"},
		{"usage unknown", false, []variant.Variant{plan(t, "work", "", "second"), plan(t, "second", "5")}, "work", "work"},
		{"a fallback of unknown usage is taken", false, []variant.Variant{
			plan(t, "work", "100", "second"), plan(t, "second", "")}, "second", "work second"},
		{"an unreadable fallback comes after a known one", false, []variant.Variant{
			plan(t, "work", "100", "second", "third"), plan(t, "second", ""), plan(t, "third", "5")}, "third", "work second third"},
		{"a deleted fallback is skipped", false, []variant.Variant{
			plan(t, "work", "100", "deleted", "real"), plan(t, "real", "5")}, "real", "work real"},
		{"another CLI's account is no fallback", false, []variant.Variant{
			plan(t, "work", "100", "other"), {CLI: "codex", Name: "other", Home: "/tmp/o"}}, "work", "work"},
		{"a provider preset has no plan to ask about", false, []variant.Variant{plan(t, "work", "100", "glm"), preset}, "glm", "work"},
		{"without a failover list nothing is asked", false, []variant.Variant{plan(t, "work", "100"), plan(t, "second", "5")}, "work", ""},
		{"an explicit choice is kept", true, []variant.Variant{plan(t, "work", "100", "second"), plan(t, "second", "5")}, "work", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probed := fakeClaude(t)
			vs := &variant.Store{Variants: tc.variants}
			got, note := Failover(t.Context(), vs, &vs.Variants[0], tc.explicit)
			if got.Name != tc.want {
				t.Errorf("picked @%s, want @%s", got.Name, tc.want)
			}
			if p := strings.Join(probed(), " "); p != tc.probed {
				t.Errorf("probed %q, want %q", p, tc.probed)
			}
			want := ""
			if tc.want != "work" {
				want = "claude@work is at 100% — switching to @" + tc.want
			}
			if note != want {
				t.Errorf("note = %q, want %q", note, want)
			}
		})
	}
	if v, note := Failover(t.Context(), &variant.Store{}, nil, false); v != nil || note != "" {
		t.Errorf("nil variant: %v %q", v, note)
	}
}

func TestFailoverRefreshesAStaleReading(t *testing.T) {
	probed := fakeClaude(t)
	vs := &variant.Store{Variants: []variant.Variant{plan(t, "work", "20", "spare"), plan(t, "spare", "5")}}
	read := func(i, pct int, age time.Duration) {
		usageFile.edit(func(m map[string]Usage) {
			m[cacheKey(&vs.Variants[i])] = Usage{Windows: []Window{{Name: "week", Pct: pct}}, CheckedAt: time.Now().Add(-age)}
		})
	}
	read(0, 100, time.Hour)
	if got, _ := Failover(t.Context(), vs, &vs.Variants[0], false); got.Name != "work" || len(probed()) != 1 {
		t.Errorf("a reading from an hour ago decided: @%s, probed %v", got.Name, probed())
	}
	read(0, 100, 0)
	read(1, 1, 0)
	if got, _ := Failover(t.Context(), vs, &vs.Variants[0], false); got.Name != "spare" || len(probed()) != 1 {
		t.Errorf("fresh readings were not used: @%s, probed %v", got.Name, probed())
	}
}

// codexRollout writes a rollout whose last response reported pct of the week.
func codexRollout(t *testing.T, home, name string, pct float64, at, resets time.Time) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "12", "20")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := func(limit string, pct float64) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":%q,"primary":{"used_percent":%g,"window_minutes":10080,"resets_at":%d},"secondary":null,"plan_type":"pro"}}}`,
			at.UTC().Format(time.RFC3339Nano), limit, pct, resets.Unix())
	}
	body := strings.Join([]string{
		`{"type":"session_meta","payload":{}}`, line("codex", 1), line("codex", pct), line("codex_one_model", 100),
		`{"timestamp":"2026-12-20T10:00:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":null}}`,
		`{"type":"response_item","payload":{"text":"` + strings.Repeat("x", 4096) + `"}}`, "",
	}, "\n")
	path := filepath.Join(dir, "rollout-"+name+".jsonl")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func codexAccount(t *testing.T, name string, failover ...string) variant.Variant {
	t.Helper()
	return variant.Variant{CLI: "codex", Name: name, Home: filepath.Join(t.TempDir(), name), Failover: failover}
}

// ReportsPlan covers codex as well as claude, so codex accounts fail over too.
func TestFailoverSwitchesCodexAccounts(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	now := time.Now()
	vs := &variant.Store{Variants: []variant.Variant{
		codexAccount(t, "work", "full", "new", "spare"), codexAccount(t, "full"), codexAccount(t, "new"), codexAccount(t, "spare"),
	}}
	codexRollout(t, vs.Variants[0].Home, "a", 100, now.Add(-time.Hour), now.Add(time.Hour))
	codexRollout(t, vs.Variants[1].Home, "a", 100, now.Add(-time.Hour), now.Add(time.Hour))
	codexRollout(t, vs.Variants[3].Home, "a", 12, now.Add(-time.Hour), now.Add(time.Hour))
	got, note := Failover(t.Context(), vs, &vs.Variants[0], false)
	if got.Name != "spare" || note != "codex@work is at 100% — switching to @spare" {
		t.Errorf("picked @%s, note %q", got.Name, note)
	}
}

func TestCodexLimitsAreTheNewestReadingAndEndAtTheReset(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	now := time.Now().Truncate(time.Second)
	v := codexAccount(t, "work")
	codexRollout(t, v.Home, "older", 100, now.Add(-48*time.Hour), now.Add(time.Hour))
	codexRollout(t, v.Home, "newer", 26.4, now.Add(-2*time.Hour), now.Add(time.Hour))
	u := UsageFor(t.Context(), &v, false)
	if len(u.Windows) != 1 || u.Windows[0].Name != "week" || u.Windows[0].Pct != 26 || !u.AsOf.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("usage = %+v, want the newer rollout's 26%%", u)
	}
	w := u.Windows[0]
	if w.Used(now) != 26 || w.Resets(now) == "" {
		t.Errorf("before the reset: %d%% %q", w.Used(now), w.Resets(now))
	}
	if after := now.Add(time.Hour); w.Used(after) != 0 || w.Resets(after) != "" {
		t.Errorf("after the reset: %d%% %q, want nothing used", w.Used(after), w.Resets(after))
	}

	// A login whose window started over is the one to fall back to, not from.
	spent := codexAccount(t, "spent", "work")
	codexRollout(t, spent.Home, "a", 100, now.Add(-48*time.Hour), now.Add(-time.Minute))
	vs := &variant.Store{Variants: []variant.Variant{spent, v}}
	if got, _ := Failover(t.Context(), vs, &vs.Variants[0], false); got.Name != "spent" {
		t.Errorf("failed over from a plan that had reset, to @%s", got.Name)
	}
}

func TestACancelledProbeIsNotCached(t *testing.T) {
	fakeClaude(t)
	v := plan(t, "work", "20")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	UsageFor(ctx, &v, false)
	if _, ok := CachedUsage(&v); ok {
		t.Error("a probe whose context was cancelled was written to the usage cache")
	}
}

func TestUsageForDefaultAsksTheDefaultVariant(t *testing.T) {
	probed := fakeClaude(t)
	v := plan(t, "work", "42")
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	v.Default = true
	if _, err := vs.Add(v); err != nil {
		t.Fatal(err)
	}
	if err := vs.SetDefault("claude", "work"); err != nil {
		t.Fatal(err)
	}
	if u := UsageForDefault(t.Context(), "claude"); len(u.Windows) != 1 || u.Windows[0].Pct != 42 || strings.Join(probed(), " ") != "work" {
		t.Errorf("usage %+v, probed %v; want the default variant's 42", u, probed())
	}
}

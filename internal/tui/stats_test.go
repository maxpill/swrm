// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/stats"
)

// Every window is a gauge with its reset, then how old the reading is, then
// what else the probe learned.
func TestUsageLinesListEveryWindowThenTheNotes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	u := account.Usage{
		Windows: []account.Window{{Name: "session", Pct: 98, ResetsAt: now.Add(time.Hour)}, {Name: "week", Pct: 25}},
		Note:    "some new wording\n\n  about limits  \n", CheckedAt: now, AsOf: now.Add(-3 * time.Hour),
	}
	want := []string{"session  ━━━━━  98%  resets 13:00", "week     ━━───  25%  ", "read 3h ago", "some new wording", "about limits"}
	got := strings.Split(ansi.Strip(strings.Join(usageLines(NewTheme(), u, now, 30), "\n")), "\n")
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := usageLines(NewTheme(), account.Usage{}, now, 30); got != nil {
		t.Errorf("empty probe: %q", got)
	}
}

// The quota panel spawns vendor CLIs and opens databases. View must render
// only what a quotaMsg already delivered — the paint path does no I/O.
func TestStatsViewRendersNoQuotaUntilItArrives(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.report = &stats.Report{}

	if out := s.View(frameOf(wideWidth)); strings.Contains(out, "live quota") {
		t.Fatalf("quota panel rendered before any probe returned:\n%s", out)
	}

	scr, _ := s.Update(quotaMsg{quota: []quotaEntry{
		{cli: "codex", usage: account.Usage{Note: "Model: gpt-5.6-terra"}},
	}})
	out := scr.View(frameOf(wideWidth))
	if !strings.Contains(out, "live quota") || !strings.Contains(out, "gpt-5.6-terra") {
		t.Fatalf("quota panel missing after quotaMsg:\n%s", out)
	}
}

func TestStatsRefreshRequeriesQuota(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.report = &stats.Report{}
	s.quota = []quotaEntry{{cli: "codex", usage: account.Usage{Note: "stale"}}}

	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmd == nil {
		t.Fatal("r produced no command, so quota can never refresh")
	}
}

// A window past its reset reads as reset on the next paint, not as the probe saw it.
func TestStatsQuotaAdvancesWithTheClock(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	probe := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	now := probe
	s := newStatsScreen(NewTheme())
	s.now = func() time.Time { return now }
	s.report = &stats.Report{}
	u := account.Usage{CheckedAt: probe, Windows: []account.Window{{Name: "session", Pct: 98, ResetsAt: probe.Add(time.Hour)}}}
	s.Update(quotaMsg{quota: []quotaEntry{{cli: "claude", usage: u, at: probe}}})
	if out := s.View(frameOf(wideWidth)); !strings.Contains(out, "98%") {
		t.Fatalf("before the reset:\n%s", out)
	}
	now = probe.Add(2 * time.Hour)
	if out := s.View(frameOf(wideWidth)); strings.Contains(out, "98%") {
		t.Errorf("window past its reset still at 98%%:\n%s", out)
	}
}

// A reading from weeks ago is not what the plan stands at, and one slow CLI
// must not hold up or use up the time of the rest.
func TestStatsReadsAStalePlanAnewOneCommandPerCLI(t *testing.T) {
	hermeticHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho 'Current session: 12% used'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	std := variant.StandardBlueprint("claude")
	if u := account.UsageFor(t.Context(), &std, false); !u.Known() {
		t.Fatalf("no reading to age: %+v", u)
	}
	usageFile := filepath.Join(config.CacheDir(), "account-usage.json")
	data, err := os.ReadFile(usageFile)
	if err != nil {
		t.Fatal(err)
	}
	var cached map[string]map[string]any
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatal(err)
	}
	for _, u := range cached {
		u["checkedAt"] = time.Now().Add(-24 * time.Hour)
		u["windows"] = []account.Window{{Name: "session", Pct: 99}}
	}
	if data, err = json.Marshal(cached); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usageFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newStatsScreen(NewTheme())
	s.report = &stats.Report{}
	cmds, ok := cmdList(s.quotaCmd()())
	if !ok || len(cmds) != len(quotaCLIs) {
		t.Fatalf("%d commands, want one per CLI", len(cmds))
	}
	for i := len(cmds) - 1; i >= 0; i-- {
		s.Update(cmds[i]())
	}
	if got := s.quota[0].usage.Windows; len(got) != 1 || got[0].Pct != 12 {
		t.Errorf("claude shows %+v, want a new reading", got)
	}
	for i, q := range s.quota {
		if q.cli != quotaCLIs[i] {
			t.Errorf("row %d is %s, want %s whatever order they land in", i, q.cli, quotaCLIs[i])
		}
	}
}

func TestStatsRefreshIgnoredWhileBusy(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.busy = true
	if _, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}); cmd != nil {
		t.Fatal("r started another load while one was running")
	}
}

func TestStaleQuotaIsDropped(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.quotaGen = 2
	s.Update(quotaMsg{gen: 2, quota: []quotaEntry{{cli: "codex", usage: account.Usage{Note: "NEW"}}}})
	s.Update(quotaMsg{gen: 1, quota: []quotaEntry{{cli: "codex", usage: account.Usage{Note: "OLD"}}}})
	if len(s.quota) != 1 || s.quota[0].usage.Note != "NEW" {
		t.Fatalf("an older probe overwrote newer data: %+v", s.quota)
	}
}

func TestStatsBarsTieBreakByName(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	var entries []stats.Entry
	for _, c := range []string{"opencode", "codex", "claude", "antigravity", "gemini", "amp", "zed", "kilo"} {
		entries = append(entries, stats.Entry{Client: c, Cost: 1})
	}
	s.report = &stats.Report{Entries: entries}
	first := ansi.Strip(s.View(frameOf(wideWidth)))
	for range 20 {
		if got := ansi.Strip(s.View(frameOf(wideWidth))); got != first {
			t.Fatalf("equal-cost bars reordered between renders:\n%s\n--\n%s", first, got)
		}
	}
	if strings.Index(first, "amp") > strings.Index(first, "zed") {
		t.Fatalf("ties are not in name order:\n%s", first)
	}
}

func statsFixture(t *testing.T) *statsScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.quota = []quotaEntry{
		{cli: "claude", usage: account.Usage{Note: "a\nb\nc\nd\ne\nf"}},
		{cli: "antigravity", usage: account.Usage{Note: "d"}},
		{cli: "codex", usage: account.Usage{Note: "e"}},
		{cli: "opencode", usage: account.Usage{Note: "the last line"}},
	}
	s.report = &stats.Report{Entries: []stats.Entry{
		{Client: "claude", Model: "m1", Cost: 9, MessageCount: 1},
		{Client: "codex", Model: "m2", Cost: 8, MessageCount: 1},
		{Client: "opencode", Model: "m3", Cost: 7, MessageCount: 1},
	}}
	s.Update(tea.WindowSizeMsg{Width: wideWidth, Height: testHeight})
	return s
}

func TestStatsFitsItsFrameAndScrollsToTheEnd(t *testing.T) {
	s := statsFixture(t)
	f := frameOf(wideWidth)
	view := s.View(f)
	if n := strings.Count(view, "\n") + 1; n > f.Height {
		t.Fatalf("stats view is %d lines in a %d-line frame", n, f.Height)
	}
	if strings.Contains(view, "the last line") {
		t.Fatal("fixture fits the frame; the test proves nothing")
	}
	if !strings.Contains(ansi.Strip(view), "all time") {
		t.Fatal("the range strip is gone")
	}
	s.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	view = s.View(f)
	if !strings.Contains(view, "the last line") {
		t.Errorf("pgdn did not reach the end:\n%s", ansi.Strip(view))
	}
	if !strings.Contains(ansi.Strip(view), "all time") {
		t.Error("the range strip scrolled away")
	}
	if n := strings.Count(view, "\n") + 1; n > f.Height {
		t.Errorf("scrolled view is %d lines in a %d-line frame", n, f.Height)
	}
	for range 50 {
		s.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	s.Update(tea.KeyMsg{Type: tea.KeyUp})
	if strings.Contains(s.View(f), "the last line") {
		t.Error("one ↑ after holding ↓ did not move: the offset ran past the end")
	}
}

func TestGoldenStatsFitsTheFrame(t *testing.T) {
	f := frameOf(wideWidth)
	if n := strings.Count(strings.TrimRight(readGolden(t, "TestGoldenStats"), "\n"), "\n") + 1; n > f.Height {
		t.Errorf("TestGoldenStats.golden is %d lines in a %d-line frame", n, f.Height)
	}
}

func readGolden(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStaleStatsRangeIsDropped(t *testing.T) {
	r := newTestRoot(t)
	stats := r.screens[ScreenStats].(*statsScreen)
	stats.rng, stats.busy = "week", true
	r.Update(statsMsg{rng: "month"})
	if !stats.busy {
		t.Error("a result for another range settled the screen")
	}
}

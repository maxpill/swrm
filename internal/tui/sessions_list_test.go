// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
)

func headings(s *sessionsScreen) []string {
	var out []string
	for _, r := range s.rows {
		if r.isHeader {
			out = append(out, r.heading)
		}
	}
	return out
}

func TestPinnedSessionsLeadUnderTheirOwnHeading(t *testing.T) {
	s := newTestSessions(t)
	if hs := headings(s); len(hs) < 2 || hs[0] != "Pinned" || hs[1] != "Today" {
		t.Fatalf("headings = %q, want Pinned before the days", hs)
	}
	if got := sessionRows(s)[0].session.ID; got != "ddd" {
		t.Errorf("first session = %q, want the pinned one", got)
	}
}

// Ranked rows are out of date order, where a day heading would turn up over
// nearly every one.
// A date would turn up over nearly every row of a ranked list.
func TestRankedListsHaveNoDayHeadings(t *testing.T) {
	s := newTestSessions(t)
	s.sortByCost = true
	s.rebuild()
	if hs := headings(s); len(hs) != 0 {
		t.Errorf("cost order has headings %q", hs)
	}
	s.sortByCost = false
	s.filter.SetValue("e")
	s.rebuild()
	if hs := headings(s); len(hs) != 0 {
		t.Errorf("a ranked filter has headings %q", hs)
	}
	s.filter.SetValue("cli:claude")
	s.rebuild()
	if len(headings(s)) == 0 {
		t.Error("a field filter keeps date order, so it keeps its headings")
	}
}

func TestDayHeadingTotalsWhatIsUnderIt(t *testing.T) {
	s := newTestSessions(t)
	s.Update(costsMsg{costs: map[string]float64{"claude/aaa": 12.34, "codex/bbb": 0.02}})
	var want float64
	var count, n int
	for _, r := range s.rows {
		if r.isHeader && r.heading == "Today" {
			want, count = r.cost, r.count
		}
	}
	var sum float64
	under := false
	for _, r := range s.rows {
		if r.isHeader {
			under = r.heading == "Today"
			continue
		}
		if under && !r.isNewChat {
			n++
			sum += s.costs[r.session.CLI+"/"+r.session.ID]
		}
	}
	if count != n || n == 0 || math.Abs(want-sum) > 1e-9 {
		t.Errorf("Today says %d sessions and $%.2f, its rows are %d and $%.2f", count, want, n, sum)
	}
}

func TestHomeIsATildeNotAProject(t *testing.T) {
	if got := projectName("/Users/test", "/Users/test"); got != "~" {
		t.Errorf("home = %q, want ~", got)
	}
	if got := projectName("/Users/test/swrm", "/Users/test"); got != "swrm" {
		t.Errorf("project = %q, want swrm", got)
	}
}

func TestClickSelectsThenOpens(t *testing.T) {
	s := previewScreen(t)
	adapter.Register(fakeConvAdapter{})
	for i := range s.cache.Sessions {
		s.cache.Sessions[i].CLI = "fakeconv"
	}
	s.rebuild()
	s.View(frameOf(wideWidth))
	target := lastSessionRow(s)
	click := func(x, row int) tea.Cmd {
		_, cmd := s.Update(tea.MouseMsg{
			X: x, Y: headerHeight + row - s.windowStart,
			Action: tea.MouseActionPress, Button: tea.MouseButtonLeft,
		})
		return cmd
	}
	click(5, target)
	if s.cursor != target || s.reader != nil {
		t.Fatalf("a click left the cursor on %d (reader %v), want row %d selected", s.cursor, s.reader != nil, target)
	}
	click(5, firstSessionRow(s)-1)
	if s.cursor != target {
		t.Error("a click on a heading moved the cursor")
	}
	click(wideWidth-5, firstSessionRow(s))
	if s.cursor != target {
		t.Error("a click on the preview moved the cursor")
	}
	click(5, target)
	if s.reader == nil {
		t.Error("a click on the selected row did not open the reader")
	}
}

func TestRelativeTimesOnlyWhereTheDayIsNotNamed(t *testing.T) {
	s := newTestSessions(t)
	for _, r := range sessionRows(s) {
		named := !r.session.LastActiveAt.IsZero() && fixtureTime.Sub(r.session.LastActiveAt) > 36*time.Hour && r.session.ID != "ddd"
		if named && !r.clock {
			t.Errorf("%s is under a dated heading and should show its clock time", r.session.ID)
		}
		if r.session.ID == "ddd" && r.clock {
			t.Error("a pinned row has no date above it, so a clock time alone says nothing")
		}
	}
}

// Greys must keep their contrast on tinted backgrounds as well as on black.
func TestThemeGreysReadOnATintedBackground(t *testing.T) {
	grey := func(code string) float64 {
		n, err := strconv.Atoi(code)
		if err != nil || n < 232 || n > 255 {
			t.Fatalf("%q is not on the grey ramp", code)
		}
		return luminance(float64(8+10*(n-232)), float64(8+10*(n-232)), float64(8+10*(n-232)))
	}
	contrast := func(a, b float64) float64 { return (max(a, b) + 0.05) / (min(a, b) + 0.05) }
	dracula, white := luminance(0x28, 0x2a, 0x36), luminance(255, 255, 255)
	for _, tc := range []struct {
		name        string
		dark, light string
		min         float64
	}{
		{"dim", colDim.Dark, colDim.Light, 4.5},
		{"faint", colFaint.Dark, colFaint.Light, 3},
		{"rule", colRule.Dark, colRule.Light, 1.5},
		{"bar", colBar.Dark, colBar.Light, 1.3},
	} {
		if c := contrast(grey(tc.dark), dracula); c < tc.min {
			t.Errorf("%s on Dracula is %.2f:1, want %.1f:1", tc.name, c, tc.min)
		}
		if c := contrast(grey(tc.light), white); c < tc.min {
			t.Errorf("%s on white is %.2f:1, want %.1f:1", tc.name, c, tc.min)
		}
	}
}

func luminance(r, g, b float64) float64 {
	lin := func(v float64) float64 {
		if v /= 255; v <= 0.04045 {
			return v / 12.92
		} else {
			return math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

func TestQuotaLineDrawsALimitAsAGauge(t *testing.T) {
	th := NewTheme()
	now := time.Now()
	for used, filled := range map[int]int{0: 0, 1: 1, 50: 10, 100: 20, 130: 20} {
		u := account.Usage{Windows: []account.Window{{Name: "session", Pct: used, Reset: "Aug 3"}}, CheckedAt: now}
		got := ansi.Strip(strings.Join(usageLines(th, u, now, 80), "\n"))
		if n := strings.Count(got, "━"); n != filled || strings.Count(got, "━")+strings.Count(got, "─") != 20 {
			t.Errorf("%d%%: %q has %d cells filled, want %d of 20", used, got, n, filled)
		}
		if !strings.Contains(got, "resets Aug 3") {
			t.Errorf("%d%%: %q lost the reset time", used, got)
		}
	}
	u := account.Usage{Note: "Model: default · 11 sessions", CheckedAt: now}
	if got := ansi.Strip(strings.Join(usageLines(th, u, now, 80), "\n")); got != "Model: default · 11 sessions" {
		t.Errorf("a line that is no limit came out as %q", got)
	}
}

func TestHbarEndsOnAnEighth(t *testing.T) {
	for share, want := range map[float64]string{0: "", 1: "████", 0.5: "██", 0.375: "█▌", 0.0001: "▏"} {
		if got := hbar(share, 4); got != want {
			t.Errorf("hbar(%v) = %q, want %q", share, got, want)
		}
	}
}

func TestCostsErrorKeepsThePreviousPrices(t *testing.T) {
	s := newTestSessions(t)
	s.costs = map[string]float64{"claude/ddd": 1.5}
	s.Update(costsMsg{err: errors.New("timeout")})
	if s.costs["claude/ddd"] != 1.5 {
		t.Errorf("a failed costs run wiped the prices: %v", s.costs)
	}
}

func TestSessionListFooterOffersFork(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = firstSessionRow(s)
	if got := helps(s.Keys()); !strings.Contains(got, "f fork") {
		t.Errorf("list keys %q do not offer f", got)
	}
}

func TestViewListSurvivesNegativeRows(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = firstSessionRow(s)
	showMessages(s, readerFixtureMessages())
	f := Frame{Width: 140, Height: 1, T: NewTheme()}
	_ = s.viewList(f, f.Height-2)
}

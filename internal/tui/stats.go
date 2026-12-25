// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/stats"
)

type statsMsg struct {
	report *stats.Report
	err    error
	rng    string // the range this was fetched for
	gen    int
}

type quotaMsg struct {
	quota []quotaEntry
	gen   int
}

// quotaEntry is one CLI's account status as it stood at a moment.
type quotaEntry struct {
	cli   string
	usage account.Usage
	at    time.Time
}

type statsScreen struct {
	t        *Theme
	report   *stats.Report
	err      error
	busy     bool
	rng      string
	gen      int // latest statsCmd; older results are dropped
	quota    []quotaEntry
	quotaGen int // latest quotaCmd; older probes are dropped
	spin     spinner.Model
	refresh  key.Binding
	prev     key.Binding
	next     key.Binding
	now      func() time.Time
	scroll   scroller
	width    int
	height   int
}

// ranges are a segmented control stepped with ←/→ rather than spending four
// bindings.
var statsRanges = []string{"", "month", "week", "today"}

func rangeLabel(rng string) string {
	if rng == "" {
		return "all time"
	}
	return rng
}

func newStatsScreen(t *Theme) *statsScreen {
	return &statsScreen{
		t:       t,
		spin:    newSpinner(t),
		now:     time.Now,
		refresh: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
		prev:    key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/→", "range")),
		next:    key.NewBinding(key.WithKeys("right", "l")),
	}
}

func (s *statsScreen) ID() ScreenID    { return ScreenStats }
func (s *statsScreen) Capturing() bool { return false }
func (s *statsScreen) Keys() []key.Binding {
	return []key.Binding{s.prev, s.refresh}
}

func (s *statsScreen) Status() string {
	if s.busy {
		return s.spin.View() + s.t.Dim.Render(" scanning usage data…")
	}
	return s.t.Dim.Render(rangeLabel(s.rng))
}

func (s *statsScreen) Init() tea.Cmd {
	s.busy = true
	return tea.Batch(s.spin.Tick, s.statsCmd(false), s.quotaCmd())
}

// dollars marks an amount priced from a model family with "~": the price table
// has no entry for the model.
func dollars(v float64, estimated bool) string {
	if estimated {
		return fmt.Sprintf("~$%.2f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// quotaCLIs are the CLIs that report something useful about their account.
var quotaCLIs = []string{"claude", "antigravity", "codex", "opencode"}

// quotaCmd probes every CLI's account status, each in its own command so a slow
// one holds up nobody. A probe spawns subprocesses, opens SQLite databases and
// writes a cache file, so it runs here and never in View.
func (s *statsScreen) quotaCmd() tea.Cmd {
	s.quotaGen++
	gen := s.quotaGen
	cmds := make([]tea.Cmd, 0, len(quotaCLIs))
	for _, cli := range quotaCLIs {
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			return quotaMsg{quota: []quotaEntry{{cli: cli, usage: account.UsageForDefault(ctx, cli), at: time.Now()}}, gen: gen}
		})
	}
	return tea.Batch(cmds...)
}

// statsCmd serves a fresh cached report instantly and otherwise rescans off
// the paint path. force skips the cache — it is what `r` means.
func (s *statsScreen) statsCmd(force bool) tea.Cmd {
	s.gen++
	rng, gen := s.rng, s.gen
	return func() tea.Msg {
		if r, fresh := stats.Cached(rng); fresh && !force {
			return statsMsg{report: r, rng: rng, gen: gen}
		}
		r, err := stats.Fetch(context.Background(), rng)
		return statsMsg{report: r, err: err, rng: rng, gen: gen}
	}
}

func (s *statsScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if !s.busy {
			return s, nil
		}
		var cmd tea.Cmd
		s.spin, cmd = s.spin.Update(msg)
		return s, cmd

	case statsMsg:
		if msg.rng != s.rng || msg.gen != s.gen {
			return s, nil // the range moved on while this was in flight
		}
		s.busy = false
		s.report, s.err = msg.report, msg.err
		return s, nil

	case quotaMsg:
		if msg.gen != s.quotaGen {
			return s, nil
		}
		for _, q := range msg.quota {
			s.quota = append(slices.DeleteFunc(s.quota, func(old quotaEntry) bool { return old.cli == q.cli }), q)
		}
		slices.SortFunc(s.quota, func(a, b quotaEntry) int {
			return slices.Index(quotaCLIs, a.cli) - slices.Index(quotaCLIs, b.cli)
		})
		return s, nil

	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		return s, nil

	case tea.MouseMsg:
		s.scroll.by(wheelStep(msg), lineCount(s.body(s.t, s.width)), s.height-chromeHeight-statsHead)
		return s, nil

	case tea.KeyMsg:
		if s.scroll.scroll(msg, lineCount(s.body(s.t, s.width)), s.height-chromeHeight-statsHead) {
			return s, nil
		}
		switch {
		case key.Matches(msg, s.refresh):
			if s.busy {
				return s, nil
			}
			s.busy, s.err = true, nil
			return s, tea.Batch(s.spin.Tick, s.statsCmd(true), s.quotaCmd())
		case key.Matches(msg, s.prev):
			return s, s.step(-1)
		case key.Matches(msg, s.next):
			return s, s.step(1)
		}
	}
	return s, nil
}

// step moves to the next or previous range and reloads it.
func (s *statsScreen) step(delta int) tea.Cmd {
	i := s.rangeIndex()
	n := len(statsRanges)
	s.rng = statsRanges[((i+delta)%n+n)%n]
	s.busy, s.report, s.err, s.scroll = true, nil, nil, scroller{}
	return tea.Batch(s.spin.Tick, s.statsCmd(false))
}

func (s *statsScreen) rangeIndex() int {
	for i, r := range statsRanges {
		if r == s.rng {
			return i
		}
	}
	return 0
}

// statsHead is the range strip and the blank line under it, which stay put
// while the rest scrolls.
const statsHead = 2

func (s *statsScreen) View(f Frame) string {
	t := f.T
	// The range strip stays put through errors, reloads and scrolling, so the
	// screen never loses the one control it has.
	labels := make([]string, 0, len(statsRanges))
	for _, r := range statsRanges {
		labels = append(labels, rangeLabel(r))
	}
	head := "  " + segments(t, labels, s.rangeIndex(), false) + "\n\n"
	return head + s.scroll.window(t, s.body(t, f.Width), f.Height-statsHead)
}

// body is everything under the range strip.
func (s *statsScreen) body(t *Theme, width int) string {
	switch {
	case s.err != nil:
		return wrapped(t.Err, "  ", s.err.Error(), width)
	case s.report == nil && s.busy:
		return t.Faint.Render("  scanning usage data…")
	case s.report == nil:
		return t.Faint.Render("  press r to load")
	}

	var b strings.Builder
	byClient := s.report.ByClient()
	clients := make([]string, 0, len(byClient))
	var total, maxCost float64
	msgs, estimated := 0, false
	for c, e := range byClient {
		estimated = estimated || e.Estimated
		clients = append(clients, c)
		total += e.Cost
		msgs += e.MessageCount
		maxCost = max(maxCost, e.Cost)
	}
	sort.Slice(clients, func(i, j int) bool {
		if ci, cj := byClient[clients[i]].Cost, byClient[clients[j]].Cost; ci != cj {
			return ci > cj
		}
		return clients[i] < clients[j]
	})

	fmt.Fprintf(&b, "  %s  %s\n\n",
		t.Title.Render(dollars(total, estimated)),
		t.Faint.Render(fmt.Sprintf("%d msgs · %d models", msgs, len(s.report.Entries))))

	const barWidth = 28
	for _, c := range clients {
		e := byClient[c]
		share := 0.0
		if maxCost > 0 {
			share = e.Cost / maxCost
		}
		fmt.Fprintf(&b, "  %s %s  %s %s\n",
			t.CLIBadge(c)+"    ",
			fmt.Sprintf("%9s", dollars(e.Cost, e.Estimated)),
			pad(t.CLI(c).Render(hbar(share, barWidth)), barWidth),
			t.Faint.Render(fmt.Sprintf("%d msgs", e.MessageCount)))
	}

	if spark := s.viewSparkline(t, width); spark != "" {
		b.WriteString("\n" + spark + "\n")
	}

	b.WriteString("\n  " + t.Faint.Render("by model") + "\n")
	entries := append([]stats.Entry(nil), s.report.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Cost > entries[j].Cost })
	shown := 0
	for _, e := range entries {
		if shown >= 8 || e.Cost < 0.01 {
			break
		}
		fmt.Fprintf(&b, "  %s  %s %s\n",
			fmt.Sprintf("%9s", dollars(e.Cost, e.Estimated)),
			t.CLIBadge(e.Client)+"    ",
			t.Dim.Render(e.Model))
		shown++
	}
	if shown == 0 {
		b.WriteString(t.Faint.Render("    nothing above $0.01 in this range") + "\n")
	}

	if len(s.quota) > 0 {
		b.WriteString("\n  " + t.Faint.Render("live quota & account status") + "\n")
		indent := strings.Repeat(" ", badgeWidth+4)
		for _, q := range s.quota {
			lines := usageLines(t, q.usage, s.now(), width-badgeWidth-7)
			if len(lines) == 0 {
				lines = []string{t.Dim.Render("active")}
			}
			for i, l := range lines {
				lead := indent
				if i == 0 {
					lead = t.CLIBadge(q.cli) + "    "
				}
				fmt.Fprintf(&b, "  %s %s\n", lead, l)
			}
		}
	}
	return b.String()
}

// barEighths are the partial cells a bar ends with, an eighth to seven eighths.
var barEighths = []rune("▏▎▍▌▋▊▉")

// hbar draws a share of width to an eighth of a cell. Anything above zero shows.
func hbar(share float64, width int) string {
	n := int(share * float64(width*8))
	if share > 0 {
		n = max(1, n)
	}
	bar := strings.Repeat("█", n/8)
	if r := n % 8; r > 0 {
		bar += string(barEighths[r-1])
	}
	return bar
}

// usageLines draws a plan's windows as gauges in width, then what else the
// probe learned.
func usageLines(t *Theme, u account.Usage, now time.Time, width int) []string {
	names, tails := 0, 0
	for _, w := range u.Windows {
		names = max(names, ansi.StringWidth(w.Name))
		tails = max(tails, ansi.StringWidth(resetText(w, now)))
	}
	size := min(20, max(5, width-names-tails-9))
	var out []string
	for _, w := range u.Windows {
		used := w.Used(now)
		filled := min(size, (used*size+99)/100)
		style := t.Good
		switch {
		case used >= 90:
			style = t.Err
		case used >= 70:
			style = t.Warn
		}
		out = append(out, t.Dim.Render(pad(onOneLine(w.Name), names))+"  "+
			style.Render(strings.Repeat("━", filled))+t.Rule.Render(strings.Repeat("─", size-filled))+
			fmt.Sprintf(" %3d%%  ", used)+t.Faint.Render(resetText(w, now)))
	}
	if age := u.Age(now); len(out) > 0 && age != "" {
		out = append(out, t.Faint.Render(age))
	}
	for _, l := range u.Notes() {
		out = append(out, t.Dim.Render(clip(onOneLine(l), width)))
	}
	return out
}

func resetText(w account.Window, now time.Time) string {
	if at := w.Resets(now); at != "" {
		return "resets " + onOneLine(at)
	}
	return ""
}

// sparkChars go from lowest to highest; a zero day draws a dot instead.
var sparkChars = []rune("▁▂▃▄▅▆▇█")

func (s *statsScreen) viewSparkline(t *Theme, width int) string {
	days := s.report.Daily
	if len(days) < 2 {
		return ""
	}
	// Keep the plot inside the terminal, newest days win.
	budget := max(10, min(len(days), width-20))
	if len(days) > budget {
		days = days[len(days)-budget:]
	}

	var peak float64
	for _, d := range days {
		peak = max(peak, d.Cost)
	}
	if peak <= 0 {
		return ""
	}

	var line strings.Builder
	for _, d := range days {
		if d.Cost <= 0 {
			line.WriteString(t.Faint.Render("·"))
			continue
		}
		i := int(d.Cost / peak * float64(len(sparkChars)-1))
		line.WriteString(t.Good.Render(string(sparkChars[clampIndex(i, len(sparkChars))])))
	}

	return fmt.Sprintf("  %s %s  %s",
		t.Faint.Render(pad("daily", 12)),
		line.String(),
		t.Faint.Render(fmt.Sprintf("peak $%.2f · %d days", peak, len(days))))
}

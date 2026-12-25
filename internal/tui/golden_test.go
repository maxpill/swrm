// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"strings"

	"go/ast"
	"go/parser"
	"go/token"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/handoff"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/stats"
	"github.com/maxpill/swrm/internal/store"
)

// Golden tests pin each screen's rendering at fixed widths. They are the
// safety net for TUI refactors: layout regressions show up as a diff instead
// of as a surprise in a terminal three days later.
//
// Regenerate with: go test ./internal/tui -update

const (
	narrowWidth = 80  // no preview pane, no optional columns
	wideWidth   = 120 // split layout, branch column
	ultraWidth  = 200 // branch, model and message count
	testHeight  = 24
)

// fixtureTime is the absolute time the golden fixtures are anchored to. It
// is fixed so day headings render deterministically across runs.
var fixtureTime = time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)

// fixtureTime is a fixed clock offset base so relative times ("2h") render
// deterministically.
func fixtureSessions() []adapter.Session {
	now := fixtureTime
	return []adapter.Session{
		{CLI: "claude", ID: "aaa", Title: "Fix the pricing table", Cwd: "/w/swrm",
			Branch: "main", Model: "claude-opus-5", MessageCount: 42,
			LastActiveAt: now.Add(-2 * time.Minute), SourcePath: "/w/a.jsonl", Fingerprint: "1:1"},
		{CLI: "codex", ID: "bbb", Title: "Refactor the adapter layer", Cwd: "/w/swrm",
			Branch: "harden-daily-driver", Model: "gpt-5.6-terra",
			LastActiveAt: now.Add(-14 * time.Minute), SourcePath: "/w/b.jsonl", Fingerprint: "2:2"},
		// No branch and no model: opencode records neither, and the columns must
		// come out blank rather than invented.
		{CLI: "opencode", ID: "ccc", Title: "Add tests for sync", Cwd: "/w/other",
			MessageCount: 7,
			LastActiveAt: now.Add(-3 * time.Hour), SourcePath: "/w/c.json", Fingerprint: "3:3"},
		{CLI: "claude", ID: "ddd", Title: "Debug syntax highlighting", Cwd: "/w/gadget",
			LastActiveAt: now.Add(-50 * time.Hour), SourcePath: "/w/d.jsonl", Fingerprint: "4:4"},
		{CLI: "antigravity", ID: "eee", Title: "", Cwd: "",
			LastActiveAt: now.Add(-9 * 24 * time.Hour), SourcePath: "/w/e.db", Fingerprint: "5:5"},
	}
}

// newTestSessions builds a sessions screen over fixture data, bypassing disk.
func newTestSessions(t *testing.T) *sessionsScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	// Pinned: the default backend depends on what other tests registered.
	s.newChatBackend = "claude"
	// Freeze the clock so day headings render against the same fixed instant
	// the fixture timestamps were derived from.
	s.now = func() time.Time { return fixtureTime }
	s.cache = &session.Cache{
		Version:  session.CacheVersion,
		Sessions: fixtureSessions(),
		Meta: map[string]*session.SessionMeta{
			"claude/ddd":   {Pinned: true},
			"opencode/ccc": {Tags: []string{"infra"}},
		},
	}
	s.rebuild()
	return s
}

// sessionRows drops the pinned "new chat" action and any group headings, so
// row assertions describe sessions rather than list chrome.
func sessionRows(s *sessionsScreen) []visibleRow {
	var out []visibleRow
	for _, r := range s.rows {
		if !r.isHeader && !r.isNewChat {
			out = append(out, r)
		}
	}
	return out
}

func frameOf(w int) Frame {
	return Frame{Width: w, Height: testHeight - chromeHeight, T: NewTheme()}
}

// The cost column only appears once prices have loaded, and a session with
// no attributable usage stays blank rather than claiming $0.00.
func TestGoldenSessionsWithCosts(t *testing.T) {
	s := newTestSessions(t)
	s.Update(costsMsg{costs: map[string]float64{
		"claude/aaa":   12.34,
		"claude/ddd":   1849.13,
		"opencode/ccc": 0.02,
	}})
	golden.RequireEqual(t, []byte(s.View(frameOf(wideWidth))))
}

func TestGoldenSessionsNarrow(t *testing.T) {
	s := newTestSessions(t)
	golden.RequireEqual(t, []byte(s.View(frameOf(narrowWidth))))
}

func TestGoldenSessionsWide(t *testing.T) {
	s := newTestSessions(t)
	s.width, s.height, s.cursor = wideWidth, testHeight, firstSessionRow(s)
	showMessages(s, readerFixtureMessages())
	golden.RequireEqual(t, []byte(s.View(frameOf(wideWidth))))
}

func TestGoldenSessionsFiltered(t *testing.T) {
	s := newTestSessions(t)
	s.filter.SetValue("ref")
	s.filtering = true
	s.rebuild()
	golden.RequireEqual(t, []byte(s.View(frameOf(narrowWidth))))
}

func TestGoldenSessionsEmpty(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.newChatBackend = "claude"
	golden.RequireEqual(t, []byte(s.View(frameOf(narrowWidth))))
}

func TestGoldenStats(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.now = func() time.Time { return fixtureTime }
	// The quota panel is fed a fixture, never a probe: quotaCmd shells out to
	// the vendor CLIs, so rendering it from real state made this golden a
	// snapshot of whoever regenerated it.
	now := fixtureTime
	for cli, u := range map[string]account.Usage{
		"claude": {Windows: []account.Window{
			{Name: "session", Pct: 98, ResetsAt: now.Add(3 * time.Hour)},
			{Name: "week (all models)", Pct: 25, ResetsAt: now.Add(50 * time.Hour)},
		}},
		"antigravity": {Note: "Model: Gemini 3.6 Flash (High) · 111 conversations"},
		"codex": {Windows: []account.Window{{Name: "week", Pct: 72, ResetsAt: now.Add(70 * time.Hour)}},
			Note: "Model: gpt-5.6-terra · 182 rollout sessions", AsOf: now.Add(-2 * time.Hour)},
		"opencode": {Note: "Model: default · 11 sessions"},
	} {
		u.CheckedAt = now
		s.Update(quotaMsg{quota: []quotaEntry{{cli: cli, usage: u, at: now}}})
	}
	s.report = &stats.Report{
		Entries: []stats.Entry{
			{Client: "claude", Model: "claude-opus-4", Cost: 42.5, MessageCount: 310},
			{Client: "codex", Model: "gpt-5.4", Cost: 7.25, MessageCount: 88},
			{Client: "opencode", Model: "glm-4.6", Cost: 0.4, MessageCount: 12},
			{Client: "claude", Model: "claude-haiku-4-5", Cost: 0.004, MessageCount: 3},
		},
		Daily: []stats.DayCost{
			{Day: "2026-07-25", Cost: 1.2}, {Day: "2026-07-26", Cost: 4.8},
			{Day: "2026-07-27", Cost: 0}, {Day: "2026-07-28", Cost: 9.1},
			{Day: "2026-07-29", Cost: 6.4}, {Day: "2026-07-30", Cost: 12.0},
			{Day: "2026-07-31", Cost: 3.3}, {Day: "2026-08-01", Cost: 13.45},
		},
	}
	golden.RequireEqual(t, []byte(s.View(frameOf(wideWidth))))
}

func TestGoldenStatsEmpty(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newStatsScreen(NewTheme())
	s.report = &stats.Report{}
	golden.RequireEqual(t, []byte(s.View(frameOf(narrowWidth))))
}

func TestGoldenManage(t *testing.T) {
	m := newManageScreen(NewTheme())
	m.tab = tabSkills
	m.items[tabSkills] = []manageItem{
		{name: "flutter-bloc", detail: "skill", enabled: true},
		{name: "python-ai", detail: "skill", enabled: true},
		{name: "skill-creator", detail: "skill", enabled: false},
	}
	m.items[tabMCP] = []manageItem{
		{name: "tavily", detail: "tavily-mcp --stdio", enabled: true},
	}
	m.items[tabHooks] = []manageItem{
		{name: "no-rm-rf", detail: "deny  rm -rf *", enabled: true},
	}
	golden.RequireEqual(t, []byte(m.View(frameOf(wideWidth))))
}

func TestGoldenManageMCPTab(t *testing.T) {
	m := newManageScreen(NewTheme())
	m.tab = tabMCP
	m.items[tabMCP] = []manageItem{
		{name: "tavily", detail: "tavily-mcp --stdio", enabled: true},
		{name: "context7", detail: "https://mcp.context7.com/mcp", enabled: false},
	}
	m.syncLog, m.syncChanges = []string{"claude       mcp    → ~/.claude/mcp-local.json"}, 1
	golden.RequireEqual(t, []byte(m.View(frameOf(wideWidth))))
}

func TestGoldenHelp(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	r := newRoot(Options{})
	r.width, r.height = wideWidth, 40
	// Through the key, because that is what fills and sizes the overlay's
	// viewport — setting showHelp by hand renders an empty box.
	r.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	golden.RequireEqual(t, []byte(r.View()))
}

// TestGoldenRootChrome pins the header + status bar assembly, which every
// screen depends on and no per-screen test covers.
func TestGoldenRootChrome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	r := newRoot(Options{})
	r.screens[ScreenSessions] = newTestSessions(t)
	r.width, r.height = wideWidth, testHeight
	_, _ = r.Update(tea.WindowSizeMsg{Width: wideWidth, Height: testHeight})
	golden.RequireEqual(t, []byte(r.View()))
}

// The sync glyph tells three truths — in sync, waiting on an adoption
// decision, errored — and no glyph at all before the first sync reports.
func TestGoldenRootChromeSyncGlyph(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state syncState
	}{
		{"OK", syncOK},
		{"Pending", syncPending},
		{"Error", syncErrored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SWRM_HOME", t.TempDir())
			r := newRoot(Options{})
			r.screens[ScreenSessions] = newTestSessions(t)
			r.width, r.height = wideWidth, testHeight
			_, _ = r.Update(tea.WindowSizeMsg{Width: wideWidth, Height: testHeight})
			r.syncState = tc.state
			golden.RequireEqual(t, []byte(r.View()))
		})
	}
}

// goldenReader builds a reader over the fixture conversation.
func goldenReader(t *testing.T, width int, raw bool) *sessionsScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	th := NewTheme()
	s := newSessionsScreen(th)
	s.width, s.height = width, testHeight
	sess := adapter.Session{
		CLI: "claude", ID: "abc", Title: "unicode parser bug",
		Cwd: "/Users/test/proj", Branch: "main",
		// Offset from now, never an absolute date: the header renders a relative
		// time, so a fixed timestamp makes this golden rot by one day every day.
		LastActiveAt: time.Now().Add(-5*24*time.Hour - 2*time.Hour),
	}
	s.readerPrefs.raw = raw
	s.reader = newReader(th, sess, "/Users/test", &s.readerPrefs, width, testHeight-chromeHeight)
	s.Update(s.reader.loaded(readerFixtureMessages(), nil)())
	s.Update(keyMsg("g"))
	return s
}

// readerFrame is the reader under the header the root draws for it.
func readerFrame(s *sessionsScreen, f Frame) string { return s.Header(f.Width) + "\n" + s.View(f) }

func TestGoldenReaderNarrow(t *testing.T) {
	s := goldenReader(t, narrowWidth, true)
	golden.RequireEqual(t, []byte(readerFrame(s, frameOf(narrowWidth))))
}

func TestGoldenReaderWide(t *testing.T) {
	s := goldenReader(t, wideWidth, true)
	golden.RequireEqual(t, []byte(readerFrame(s, frameOf(wideWidth))))
}

func TestGoldenReaderMarkdown(t *testing.T) {
	s := goldenReader(t, wideWidth, false)
	golden.RequireEqual(t, []byte(readerFrame(s, frameOf(wideWidth))))
}

func TestGoldenReaderSearch(t *testing.T) {
	s := goldenReader(t, wideWidth, true)
	s.reader.query = "parser"
	s.reader.applyQuery()
	s.reader.jumpToMatch()
	golden.RequireEqual(t, []byte(readerFrame(s, frameOf(wideWidth))+"\n\n"+s.Status()))
}

// At 200 columns the list pane can afford branch, model and message count
// without clipping titles.
func TestGoldenSessionsUltraWide(t *testing.T) {
	s := newTestSessions(t)
	s.width, s.height, s.cursor = ultraWidth, testHeight, firstSessionRow(s)
	showMessages(s, readerFixtureMessages())
	golden.RequireEqual(t, []byte(s.View(frameOf(ultraWidth))))
}

func TestGoldenManageMCPForm(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabMCP
	m.openNewForm()
	m.form.fields[0].input.SetValue("tavily")
	m.form.fields[1].input.SetValue("npx")
	m.form.focusField(2)
	golden.RequireEqual(t, []byte(m.View(frameOf(wideWidth))))
}

func TestGoldenManagePolicyForm(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabHooks
	m.openNewForm()
	m.form.fields[0].input.SetValue("no-rm-rf")
	m.form.fields[2].input.SetValue("rm -rf *")
	m.form.fields[6].input.SetValue("rm -rf /tmp/x")
	m.form.onChange(m.form)
	golden.RequireEqual(t, []byte(m.View(frameOf(wideWidth))))
}

func TestGoldenSyncWalkthroughQuestion(t *testing.T) {
	s := newSyncScreen(NewTheme())
	m, _ := s.Update(syncPlanMsg{
		straightforward: []string{"Rules distribution to 4 CLIs", "Skills management: 5 skills linked"},
		pending: []store.Adoptable{
			{CLI: "claude", Kind: "mcp", Name: "tavily"},
		},
	})
	s = m.(*syncScreen)
	golden.RequireEqual(t, []byte(s.View(frameOf(wideWidth))))
}

func TestGoldenSyncPlanReady(t *testing.T) {
	s := newSyncScreen(NewTheme())
	m, _ := s.Update(syncPlanMsg{
		straightforward: []string{"Rules distribution to 4 CLIs", "Skills management: 5 skills linked"},
		pending:         nil,
		diffs:           []store.SyncDiff{{CLI: "codex", Kind: "mcp", Text: "+[mcp_servers.tavily]\n+command = \"npx\""}},
	})
	s = m.(*syncScreen)
	golden.RequireEqual(t, []byte(s.View(frameOf(wideWidth))))
}

func TestGoldenSyncDone(t *testing.T) {
	s := newSyncScreen(NewTheme())
	m, _ := s.Update(syncApplyDoneMsg{
		lines: []string{"claude rules -> CLAUDE.md", "codex rules -> AGENTS.md"},
		adopted: []store.Adoptable{
			{CLI: "claude", Kind: "mcp", Name: "tavily"},
		},
	})
	s = m.(*syncScreen)
	golden.RequireEqual(t, []byte(s.View(frameOf(wideWidth))))
}

// A golden that renders a relative time must be fed an offset from now, never a
// fixed timestamp, or it passes only on the day it was generated.
//
// Walks the AST rather than grepping, so this test's own error message cannot
// match itself.
func TestGoldenFixturesUseRelativeTimes(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "golden_test.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "LastActiveAt" {
			return true
		}
		call, ok := kv.Value.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "time" && sel.Sel.Name == "Date" {
			t.Errorf("%s pins LastActiveAt to an absolute date; use time.Now().Add(-…) "+
				"so the rendered relative time stays stable", fset.Position(kv.Pos()))
		}
		return true
	})
}

// A capturing screen that already names esc gets no second "esc" from the root.
func TestFooterSaysEscOnce(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	r := newRoot(Options{})
	s := newTestSessions(t)
	s.handoff = &handoffState{}
	r.screens[ScreenSessions] = s
	r.width, r.height = wideWidth, testHeight
	if s.Capturing() == false {
		t.Fatal("handoff modal not capturing")
	}
	lines := strings.Split(strings.TrimRight(ansi.Strip(r.View()), "\n"), "\n")
	if footer := lines[len(lines)-1]; strings.Count(footer, "esc ") != 1 {
		t.Errorf("footer names esc %d times: %q", strings.Count(footer, "esc "), footer)
	}
}

// The footer names what to press next; everything else is behind "?".
func TestFooterStaysShort(t *testing.T) {
	const most = 7
	s := newTestSessions(t)
	s.cursor = firstSessionRow(s)
	m := newManageScreen(s.t)
	m.pending = []store.Adoptable{{Name: "x"}}
	for tab := range manageTabCount {
		m.tab = tab
		if n := len(m.Keys()) + 1; n > most {
			t.Errorf("manage %s: %d keys", tab, n)
		}
	}
	if n := len(s.Keys()) + 1; n > most {
		t.Errorf("sessions: %d keys", n)
	}
	l := fixtureLoopScreen(t, wideWidth)
	for _, rounds := range []bool{true, false} {
		if l.inRounds = rounds; len(l.Keys())+1 > most {
			t.Errorf("loop, rounds %v: %d keys", rounds, len(l.Keys())+1)
		}
	}
	s = openTestReader(t, readerFixtureMessages())
	if keys := s.Keys(); len(keys) > most || keys[len(keys)-1].Help().Key != "?" {
		t.Errorf("reader: %d keys, the last %q", len(keys), keys[len(keys)-1].Help().Key)
	}

	t.Setenv("SWRM_HOME", t.TempDir())
	r := newRoot(Options{})
	r.screens[ScreenSessions] = s
	for _, width := range []int{80, 120, userWidth} {
		r.width, r.height = width, testHeight
		if frame := strings.TrimRight(ansi.Strip(r.View()), " \n"); !strings.HasSuffix(frame, "? keys") {
			t.Errorf("reader footer at %d does not end in help: %q", width, frame[strings.LastIndex(frame, "\n")+1:])
		}
	}
}

// goldenHandoff is the picker over a claude session with a preview landed:
// a native target selected, a fork, a prompt-only CLI and a broken preset.
func goldenHandoff(t *testing.T) *sessionsScreen {
	t.Helper()
	prev := append([]adapter.Adapter(nil), adapter.All()...)
	t.Cleanup(func() { adapter.Reset(prev) })
	// Exactly these: a fake left by another test must not decide the drawing.
	adapter.Reset([]adapter.Adapter{&claude.Adapter{Home: t.TempDir()}, &codex.Adapter{Home: t.TempDir()}, &antigravity.Adapter{Home: t.TempDir()}})
	s := newTestSessions(t)
	sess := fixtureSessions()[0]
	note := newTextInput(s.t, "")
	h := &handoffState{sess: sess, note: note, filter: newTextInput(s.t, ""), loaded: true, canFork: true,
		installed: map[string]adapter.Detection{
			"claude": {Installed: true, Version: "2.1.296 (Claude Code)"},
			"codex":  {Installed: true, Version: "codex-cli 0.163.0"},
		}}
	h.all = []newChatTarget{
		{id: "claude", label: "claude", cli: "claude"},
		{id: "preset:minimax", label: "minimax", cli: "claude", variant: "minimax", env: []string{"ANTHROPIC_BASE_URL=x"}},
		{id: "preset:broken", label: "broken", cli: "claude", variant: "broken", err: errors.New("$KEY is not set")},
		{id: "codex", label: "codex", cli: "codex"},
		{id: "antigravity", label: "antigravity", cli: "antigravity"},
	}
	h.targets = h.all
	h.idx = 3
	h.preview = &handoff.Preview{Delivery: handoff.Delivery{Mode: handoff.ModeNative}, Turns: 18, Total: 124,
		Omitted: 106, Files: 7, Outputs: 4, Tokens: 21400, Last: "now make CI green"}
	h.previewFor = "codex"
	s.handoff = h
	return s
}

func TestGoldenHandoffNarrow(t *testing.T) {
	golden.RequireEqual(t, []byte(goldenHandoff(t).View(frameOf(narrowWidth))))
}

func TestGoldenHandoffWide(t *testing.T) {
	golden.RequireEqual(t, []byte(goldenHandoff(t).View(frameOf(wideWidth))))
}

func TestGoldenHandoffUltra(t *testing.T) {
	golden.RequireEqual(t, []byte(goldenHandoff(t).View(frameOf(ultraWidth))))
}

func TestGoldenManageNarrow(t *testing.T) {
	m := newManageScreen(NewTheme())
	m.tab = tabCommands
	m.items[tabCommands] = []manageItem{
		{name: "audit", detail: "Audit the codebase", enabled: true},
		{name: "feature-dev", detail: "Guided feature development", enabled: false},
	}
	view := m.View(frameOf(narrowWidth))
	for _, line := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(line); w > narrowWidth {
			t.Errorf("line is %d cells wide at %d columns: %q", w, narrowWidth, line)
		}
	}
	golden.RequireEqual(t, []byte(view))
}

// userWidth is a full-screen terminal between the column tiers, where the
// list, the preview and the reader's rail all show.
const userWidth = 178

func TestGoldenSessionsWithPreview(t *testing.T) {
	s := newTestSessions(t)
	s.home = "/w"
	s.width, s.height = userWidth, testHeight
	s.Update(costsMsg{costs: map[string]float64{"claude/aaa": 12.34, "claude/ddd": 1849.13}})
	s.cursor = firstSessionRow(s)
	showMessages(s, agentMessages())
	golden.RequireEqual(t, []byte(s.View(frameOf(userWidth))))
}

func TestGoldenReaderRail(t *testing.T) {
	s := openAgentReader(t, userWidth, 46)
	s.Update(keyMsg("g"))
	golden.RequireEqual(t, []byte(readerFrame(s, Frame{Width: userWidth, Height: 46 - chromeHeight, T: s.t})))
}

func TestGoldenReaderBrief(t *testing.T) {
	s := openAgentReader(t, wideWidth, 30)
	keysTo(s, "t", "t", "g")
	golden.RequireEqual(t, []byte(readerFrame(s, Frame{Width: wideWidth, Height: 30 - chromeHeight, T: s.t})+"\n\n"+s.Status()))
}

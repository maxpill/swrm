// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/variant"
)

// registerOnce keeps the fake adapter out of every other test's registry
// while still making it available to the ones that need it.
var registerOnce sync.Once

func registerFakeAdapter() {
	registerOnce.Do(func() {
		adapter.Register(fakeResumeAdapter{})
		adapter.Register(fakeSecondAdapter{})
		adapter.Register(fakeClaudeAdapter{})
	})
}

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEscape}
	case "ctrl+right":
		return tea.KeyMsg{Type: tea.KeyCtrlRight}
	case "ctrl+left":
		return tea.KeyMsg{Type: tea.KeyCtrlLeft}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "shift+up":
		return tea.KeyMsg{Type: tea.KeyShiftUp}
	case "shift+down":
		return tea.KeyMsg{Type: tea.KeyShiftDown}
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	case "ctrl+d":
		return tea.KeyMsg{Type: tea.KeyCtrlD}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// press feeds a key to the root and drains the resulting command, returning
// whatever message it produced (nil for none).
func press(t *testing.T, r *root, key string) tea.Msg {
	t.Helper()
	m, cmd := r.Update(keyMsg(key))
	if m != tea.Model(r) {
		t.Fatal("root.Update returned a different model")
	}
	return drain(cmd)
}

// drain runs a command the way the runtime does, including every command in
// a batch, and returns the one message that carries a result. Without this a
// test only sees the batch itself, and side effects like persisting a choice
// never happen.
func drain(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if cmds, ok := cmdList(msg); ok {
		var out tea.Msg
		for _, c := range cmds {
			if got := drain(c); got != nil {
				out = got
			}
		}
		return out
	}
	return msg
}

// cmdList unpacks tea.BatchMsg and the unexported sequence message alike.
func cmdList(msg tea.Msg) ([]tea.Cmd, bool) {
	if msg == nil {
		return nil, false
	}
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeOf((tea.Cmd)(nil)) {
		return nil, false
	}
	return v.Convert(reflect.TypeOf([]tea.Cmd(nil))).Interface().([]tea.Cmd), true
}

// hermeticHome redirects HOME plus every CLI-home env var at a fresh temp
// dir. Stats scanning and quota probing walk the real filesystem, so without
// this every test that triggers statsCmd or quotaCmd spends tens of seconds
// reading the developer's actual ~/.claude, ~/.codex, ~/.local/share/opencode
// SQLite databases. Returns the home it created; tests that need a known
// HOME path call this directly instead of going through newTestRoot.
func hermeticHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_HOME", filepath.Join(home, ".config", "swrm"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("SWRM_OFFLINE", "1")
	return home
}

func newTestRoot(t *testing.T) *root {
	t.Helper()
	previousOpenTab := openTab
	openTab = func(string, string, process.Spec, []string) (string, error) { return "", nil }
	t.Cleanup(func() { openTab = previousOpenTab })
	if os.Getenv("HOME") == "" || os.Getenv("SWRM_HOME") == "" {
		hermeticHome(t)
	}
	r := newRoot(Options{})
	s := newTestSessions(t)
	s.bg = r.bg
	r.screens[ScreenSessions] = s
	r.width, r.height = wideWidth, testHeight
	return r
}

func TestNumberKeysSwitchScreens(t *testing.T) {
	r := newTestRoot(t)
	for _, tc := range []struct {
		key  string
		want ScreenID
	}{
		{"2", ScreenStats}, {"3", ScreenManage}, {"4", ScreenSync}, {"5", ScreenLoop},
		{"1", ScreenSessions},
	} {
		press(t, r, tc.key)
		if r.active != tc.want {
			t.Errorf("key %q → screen %v, want %v", tc.key, r.active, tc.want)
		}
	}
}

func TestQuitKeyIsSwallowedWhileFiltering(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)

	press(t, r, "/")
	if !s.Capturing() {
		t.Fatal("/ did not focus the filter")
	}
	// "q" must reach the filter, not quit the program.
	press(t, r, "q")
	if got := s.filter.Value(); got != "q" {
		t.Errorf("filter value = %q, want \"q\" — the root stole the keystroke", got)
	}
	// So must a screen number.
	press(t, r, "3")
	if r.active != ScreenSessions {
		t.Error("a digit typed into the filter switched screens")
	}
	if got := s.filter.Value(); got != "q3" {
		t.Errorf("filter value = %q, want \"q3\"", got)
	}
}

// A focused text input captures every plain key, so ctrl+arrows are the
// only way off such a screen. If this breaks, a filter becomes a trap.
func TestCtrlArrowsEscapeACapturingScreen(t *testing.T) {
	r := newTestRoot(t)
	press(t, r, "/")
	if !r.screens[ScreenSessions].Capturing() {
		t.Fatal("the filter should be capturing — this test would be meaningless")
	}

	press(t, r, "2")
	if r.active != ScreenSessions {
		t.Error("plain digit escaped the focused filter")
	}
	press(t, r, "ctrl+right")
	if r.active != ScreenStats {
		t.Errorf("ctrl+right → %v, want stats", r.active)
	}
	press(t, r, "ctrl+left")
	if r.active != ScreenSessions {
		t.Errorf("ctrl+left → %v, want sessions", r.active)
	}
}

// Help scrolls, so only the keys that mean "done" close it.
func TestHelpScrollsAndClosesOnEsc(t *testing.T) {
	r := newTestRoot(t)
	press(t, r, "?")
	if !r.showHelp {
		t.Fatal("? did not open help")
	}
	if !containsAll(t, r.View(), "swrm — keys", "navigation", "tab / shift+tab", "ctrl+←/→") {
		t.Error("help overlay is missing its navigation section")
	}
	press(t, r, "j")
	if !r.showHelp {
		t.Error("a scroll key closed the help overlay")
	}
	press(t, r, "esc")
	if r.showHelp {
		t.Error("esc did not close help")
	}
}

// tab/shift+tab are the primary screen switcher, and they must not fire while
// a text field has focus — there tab means something to the screen.
func TestTabCyclesScreens(t *testing.T) {
	r := newTestRoot(t)
	for _, want := range []ScreenID{ScreenStats, ScreenManage, ScreenSync, ScreenLoop, ScreenSessions} {
		press(t, r, "tab")
		if r.active != want {
			t.Fatalf("tab → %v, want %v", r.active, want)
		}
	}
	for _, want := range []ScreenID{ScreenLoop, ScreenSync, ScreenManage, ScreenStats, ScreenSessions} {
		press(t, r, "shift+tab")
		if r.active != want {
			t.Fatalf("shift+tab → %v, want %v", r.active, want)
		}
	}
}

func TestTabIsLeftToACapturingScreen(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)
	press(t, r, "/")
	if !s.Capturing() {
		t.Fatal("/ did not focus the filter")
	}
	press(t, r, "tab")
	if r.active != ScreenSessions {
		t.Error("tab typed into the filter switched screens")
	}
}

func TestEnterResumesSelectedSession(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()

	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{
		{CLI: "fakeresume", ID: "zzz", Title: "resume me", Cwd: "/tmp"},
	}
	s.rebuild()
	press(t, r, "j") // off the "new chat" row, onto the session

	msg := press(t, r, "enter")
	got, ok := msg.(resumeMsg)
	if !ok {
		t.Fatalf("enter produced %#v, want resumeMsg", msg)
	}
	if got.cli != "fakeresume" || got.spec.Args[1] != "zzz" {
		t.Errorf("resume spec = %+v", got.spec)
	}

	// The root must record it and quit, so main can exec in swrm's place.
	r.Update(got)
	if r.resume == nil || r.resumeCLI != "fakeresume" {
		t.Error("root did not record the resume target")
	}
}

// swrm opens on "new chat": starting one is the common case, so enter is
// live on it from the first frame.
func TestNewChatRowLeadsTheList(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)

	if len(s.rows) == 0 || !s.rows[0].isNewChat {
		t.Fatalf("row 0 is not the new-chat action: %+v", s.rows[0])
	}
	if !s.onNewChat() {
		t.Fatalf("opened with the cursor on row %d, want the action row", s.cursor)
	}
	if _, ok := s.selected(); ok {
		t.Error("the action row reports itself as a selected session")
	}

	// j must still reach the sessions below it.
	press(t, r, "j")
	if _, ok := s.selected(); !ok {
		t.Error("j from the action row did not reach a session")
	}
}

// Picking a CLI means running that CLI — enter hands the terminal over.
func TestNewChatLaunchesTheSelectedCLI(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.newChatBackend, s.detected = "fakeresume", true

	msg := press(t, r, "enter")
	got, ok := msg.(resumeMsg)
	if !ok {
		t.Fatalf("enter produced %#v, want a launch of the selected CLI", msg)
	}
	if got.cli != "fakeresume" || got.spec.Cmd != "fake" {
		t.Errorf("launch spec = %+v", got)
	}
	if len(got.spec.Args) != 0 {
		t.Errorf("a new chat was launched with resume args: %v", got.spec.Args)
	}

	// The root must hand the terminal over, the same as resuming does.
	r.Update(got)
	if r.resume == nil || r.resumeCLI != "fakeresume" {
		t.Error("root did not record the launch")
	}
}

func TestNewChatPresetAppearsInThePickerAndLaunchesClaudeWithItsEnvironment(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	t.Setenv("MINIMAX_API_KEY", "test-minimax-key")
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(`
[[variant]]
  cli = "claude"
  name = "minimax"
  env = [
    "ANTHROPIC_AUTH_TOKEN=$MINIMAX_API_KEY",
    "ANTHROPIC_MODEL=MiniMax-M3",
  ]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	if !s.onNewChat() {
		t.Fatalf("cursor %d is not on the new-chat row", s.cursor)
	}
	if !strings.Contains(strings.Join(s.newChatTargetIDs(), ","), "preset:minimax") {
		t.Fatalf("picker targets = %v, want minimax", s.newChatTargetIDs())
	}
	s.newChatBackend, s.detected = "preset:minimax", true
	if target, ok := s.newChatTarget(s.newChatBackend); !ok || target.err != nil {
		t.Fatalf("picker target = %+v, ok = %v", target, ok)
	}

	msg := press(t, r, "enter")
	got, ok := msg.(resumeMsg)
	if !ok {
		t.Fatalf("enter produced %#v, want a launch of the selected preset", msg)
	}
	if got.cli != "claude" || got.spec.Cmd == "" {
		t.Errorf("launch = %+v, want the Claude adapter", got)
	}
	if !strings.Contains(strings.Join(got.env, "\n"), "ANTHROPIC_AUTH_TOKEN=test-minimax-key") ||
		!strings.Contains(strings.Join(got.env, "\n"), "ANTHROPIC_MODEL=MiniMax-M3") {
		t.Errorf("launch environment = %v, want resolved MiniMax preset", got.env)
	}
}

// ←/→ pick what enter runs, wrapping in both directions, and only while the
// cursor is on the action row.
func TestNewChatBackendCyclesWithArrows(t *testing.T) {
	registerFakeAdapter()
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)
	ids := s.newChatTargetIDs()
	if len(ids) < 2 {
		t.Fatalf("the fake adapters should provide two options, got %v", ids)
	}
	s.newChatBackend = ids[0]

	press(t, r, "right")
	if s.newChatBackend != ids[1] {
		t.Errorf("→ gave %q, want %q", s.newChatBackend, ids[1])
	}
	press(t, r, "left")
	press(t, r, "left")
	if want := ids[len(ids)-1]; s.newChatBackend != want {
		t.Errorf("← past the start gave %q, want it to wrap to %q", s.newChatBackend, want)
	}

	// On a session row the arrows belong to the preview pane, not the picker.
	press(t, r, "j")
	before := s.newChatBackend
	press(t, r, "right")
	if s.newChatBackend != before {
		t.Errorf("→ on a session row changed the backend to %q", s.newChatBackend)
	}
}

// The row starts on whatever was used last, so the common case is one
// keypress. Something that is no longer an option must not stick.
func TestNewChatBackendDefaultsToTheLastUsed(t *testing.T) {
	registerFakeAdapter()
	s := newTestSessions(t)
	ids := s.newChatTargetIDs()
	if len(ids) < 2 {
		t.Fatalf("the fake adapters should provide two options, got %v", ids)
	}

	for _, want := range []string{ids[1], ids[0]} {
		s.Update(uiStateMsg{cli: want})
		if s.newChatBackend != want {
			t.Errorf("backend = %q, want the last used %q", s.newChatBackend, want)
		}
	}
	last := s.newChatBackend
	s.Update(uiStateMsg{cli: "a-cli-that-no-longer-exists"})
	if s.newChatBackend != last {
		t.Errorf("an unknown backend was adopted: %q", s.newChatBackend)
	}
	s.Update(uiStateMsg{cli: ""})
	if s.newChatBackend != last {
		t.Errorf("an empty history cleared the backend: %q", s.newChatBackend)
	}
}

// "default last" only works if the choice outlives the process.
func TestNewChatBackendChoiceIsRemembered(t *testing.T) {
	r := newTestRoot(t) // sets SWRM_HOME to a temp dir
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatBackend, s.detected = "fakeresume", true

	if got := config.LoadUIState().NewChatBackend; got != "" {
		t.Fatalf("state file already holds %q", got)
	}
	press(t, r, "enter")
	if got := config.LoadUIState().NewChatBackend; got != "fakeresume" {
		t.Errorf("saved choice = %q, want fakeresume", got)
	}

	// And it is what the next start resolves to.
	msg := uiStateCmd()()
	if got, ok := msg.(uiStateMsg); !ok || got.cli != "fakeresume" {
		t.Errorf("startup resolved %#v, want the saved choice", msg)
	}
}

// With no sessions the action row is all there is, so it must be where the
// cursor lands and the empty-state hint must still be visible.
func TestNewChatRowIsUsableWhenThereAreNoSessions(t *testing.T) {
	s := newTestSessions(t)
	s.cache.Sessions = nil
	s.rebuild()

	if !s.onNewChat() {
		t.Fatalf("cursor on row %d of %d, not the action row", s.cursor, len(s.rows))
	}
	if got := s.View(frameOf(wideWidth)); !strings.Contains(got, "new chat") ||
		!strings.Contains(got, "no sessions yet") {
		t.Errorf("empty view lost the action row or the hint:\n%s", got)
	}
}

func TestFilterRanksFuzzyMatches(t *testing.T) {
	s := newTestSessions(t)
	s.filter.SetValue("adapt")
	s.rebuild()

	rows := sessionRows(s)
	if len(rows) != 1 {
		t.Fatalf("got %d sessions, want 1", len(rows))
	}
	if rows[0].session.Title != "Refactor the adapter layer" {
		t.Errorf("matched %q", rows[0].session.Title)
	}
	if len(rows[0].match) != 5 {
		t.Errorf("got %d highlight indices, want 5", len(rows[0].match))
	}
}

// o reorders by spend, so "what did that expensive afternoon cost" is one
// keypress. Pins still lead, and sessions with no attributable cost sink
// rather than being dropped.
func TestOrderByCostSortsTheList(t *testing.T) {
	s := newTestSessions(t)
	s.Update(costsMsg{costs: map[string]float64{
		"claude/aaa":   12.34,
		"opencode/ccc": 500.00,
		"codex/bbb":    0.01,
	}})

	s.updateList(keyMsg("o"))
	if !s.sortByCost {
		t.Fatal("o did not switch the order")
	}
	rows := sessionRows(s)
	if len(rows) < 3 {
		t.Fatalf("only %d sessions in the fixture", len(rows))
	}
	// claude/ddd is pinned in the fixture and has no cost, so it still leads.
	if rows[0].session.ID != "ddd" {
		t.Errorf("first row is %q, want the pinned session regardless of cost", rows[0].session.ID)
	}
	if rows[1].session.ID != "ccc" {
		t.Errorf("second row is %q, want the $500 session", rows[1].session.ID)
	}
	if rows[2].session.ID != "aaa" {
		t.Errorf("third row is %q, want the $12.34 session", rows[2].session.ID)
	}

	// And back: recency order returns.
	s.updateList(keyMsg("o"))
	if s.sortByCost {
		t.Fatal("o did not toggle back")
	}
	if got := sessionRows(s)[1].session.ID; got != "aaa" {
		t.Errorf("after toggling back the second row is %q, want the most recent", got)
	}
}

// A session swrm cannot price must not read as free.
func TestUnpricedSessionsShowNothingNotZero(t *testing.T) {
	s := newTestSessions(t)
	before := s.View(frameOf(wideWidth))
	if strings.Contains(before, "$") {
		t.Errorf("a cost column appeared before prices loaded:\n%s", before)
	}

	s.Update(costsMsg{costs: map[string]float64{"claude/aaa": 12.34}})
	after := s.View(frameOf(wideWidth))
	if !strings.Contains(after, "$12.34") {
		t.Errorf("the known cost is missing:\n%s", after)
	}
	if strings.Contains(after, "$0.00") {
		t.Errorf("an unpriced session was rendered as free:\n%s", after)
	}
}

// Day headings are not selectable — the cursor must step over them.
func TestCursorSkipsDayHeadings(t *testing.T) {
	s := newTestSessions(t)
	s.rebuild()

	s.moveCursor(1) // off the "new chat" row, over the first heading
	if _, ok := s.selected(); !ok {
		t.Fatal("cursor landed on a heading after rebuild")
	}
	for range len(s.rows) + 2 {
		s.moveCursor(1)
		if s.cursor < len(s.rows) && s.rows[s.cursor].isHeader {
			t.Fatalf("cursor stopped on heading at row %d", s.cursor)
		}
	}
	for range len(s.rows) + 2 {
		s.moveCursor(-1)
		if s.rows[s.cursor].isHeader {
			t.Fatalf("cursor stopped on heading at row %d going up", s.cursor)
		}
	}
}

func TestDiscreteProjectDisplay(t *testing.T) {
	s := newTestSessions(t)
	view := s.View(frameOf(wideWidth))
	for _, want := range []string{"swrm · ", "other · ", "gadget · "} {
		if !strings.Contains(view, want) {
			t.Errorf("session list is missing project %q:\n%s", want, view)
		}
	}
}

func TestFlatHistorySortsFreshFirstAndSeparatesDays(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	now := time.Now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, time.Local)
	yesterday := today.AddDate(0, 0, -1)
	twoDaysAgo := today.AddDate(0, 0, -2)
	s := newSessionsScreen(NewTheme())
	s.cache = &session.Cache{
		Version: session.CacheVersion,
		Sessions: []adapter.Session{
			{CLI: "claude", ID: "old", Title: "older", LastActiveAt: yesterday},
			{CLI: "codex", ID: "fresh", Title: "fresh", LastActiveAt: today},
			{CLI: "opencode", ID: "oldest", Title: "oldest", LastActiveAt: twoDaysAgo},
		},
		Meta: map[string]*session.SessionMeta{},
	}
	s.rebuild()
	if len(s.rows) != 7 {
		t.Fatalf("rows = %#v, want action + 3 day headings + 3 sessions", s.rows)
	}
	want := []struct {
		heading string
		id      string
	}{
		{heading: "Today"},
		{id: "fresh"},
		{heading: "Yesterday"},
		{id: "old"},
		{heading: dayHeading(twoDaysAgo, today)},
		{id: "oldest"},
	}
	for i, want := range want {
		row := s.rows[i+1]
		if want.heading != "" {
			if !row.isHeader || row.heading != want.heading {
				t.Errorf("row %d = %#v, want heading %q", i+1, row, want.heading)
			}
			continue
		}
		if row.isHeader || row.session.ID != want.id {
			t.Errorf("row %d = %#v, want session %q", i+1, row, want.id)
		}
	}
	s.moveCursor(1)
	if _, ok := s.selected(); !ok || s.rows[s.cursor].isHeader {
		t.Error("cursor landed on a non-selectable day heading")
	}
}

func TestProgressiveScanKeepsSpinnerUntilLastAdapter(t *testing.T) {
	s := newTestSessions(t)
	s.scanning = 3

	for want := 2; want >= 0; want-- {
		out, _ := s.Update(scanResultMsg{pending: want})
		s = out.(*sessionsScreen)
		if s.scanning != want {
			t.Fatalf("after a result, scanning = %d, want %d", s.scanning, want)
		}
	}
	if s.Status() == "" {
		t.Error("status went blank once scanning finished")
	}
}

func containsAll(t *testing.T, s string, subs ...string) bool {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Logf("missing %q", sub)
			return false
		}
	}
	return true
}

// fakeResumeAdapter satisfies the adapter contract well enough to exercise
// the resume path.
type fakeResumeAdapter struct{}

func (fakeResumeAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakeresume", DisplayName: "fake", Binary: "fake"}
}
func (fakeResumeAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{}, nil
}
func (fakeResumeAdapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{ResumeByID: true, StructuredTranscript: true}
}
func (fakeResumeAdapter) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	return nil, adapter.ErrNotSupported
}
func (fakeResumeAdapter) Preview(context.Context, adapter.Session, int) (string, error) {
	return "", nil
}
func (fakeResumeAdapter) Transcript(context.Context, adapter.Session) (string, error) {
	return "", adapter.ErrNotSupported
}
func (fakeResumeAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return []adapter.Message{{Speaker: "You", Text: "prior context"}}, nil
}
func (fakeResumeAdapter) InitialPromptArgs(prompt string) ([]string, error) {
	return []string{prompt}, nil
}
func (fakeResumeAdapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	return process.Spec{Cmd: "fake", Args: []string{"-r", s.ID}, Dir: s.Cwd}, nil
}
func (fakeResumeAdapter) ResumeLatestCommand(string) (process.Spec, error) {
	return process.Spec{Cmd: "fake"}, nil
}
func (fakeResumeAdapter) LaunchCommand(_ string, extraArgs []string) (process.Spec, error) {
	return process.Spec{Cmd: "fake", Args: extraArgs}, nil
}
func (fakeResumeAdapter) ConfigTargets() adapter.ConfigTargets { return adapter.ConfigTargets{} }
func (fakeResumeAdapter) Descriptor() adapter.Descriptor       { return adapter.Descriptor{} }
func (fakeResumeAdapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}
func (fakeResumeAdapter) Delete(context.Context, adapter.Session) error {
	return adapter.ErrNotSupported
}
func (fakeResumeAdapter) SessionFiles(adapter.Session) []string { return nil }

// fakeSecondAdapter gives the backend picker a second option to cycle to.
type fakeSecondAdapter struct{ fakeResumeAdapter }

func (fakeSecondAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakedrv2", DisplayName: "fake2", Binary: "fake2"}
}
func (fakeSecondAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true, Version: "1.0"}, nil
}

type fakeClaudeAdapter struct{ fakeResumeAdapter }

func (fakeClaudeAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "claude", DisplayName: "Claude", Binary: "fake"}
}
func (fakeClaudeAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true, Version: "1.0"}, nil
}

type fakeForkAdapter struct{ fakeResumeAdapter }

func (fakeForkAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakefork", DisplayName: "fake fork", Binary: "fakefork"}
}
func (fakeForkAdapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{ResumeByID: true, StructuredTranscript: true, Fork: true}
}
func (fakeForkAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return []adapter.Message{
		{Speaker: "You", Text: "first", Anchor: "u1"},
		{Speaker: "Assistant", Text: "answer", Anchor: "a1"},
		{Speaker: "You", Text: "unfinished", Anchor: "u2"},
	}, nil
}
func (fakeForkAdapter) Fork(_ context.Context, sess adapter.Session, anchor string) (adapter.Session, error) {
	sess.ID += "-fork"
	sess.Title = "forked at " + anchor
	return sess, nil
}

func TestForkFromSessionListUsesLastCompleteTurnAndLeavesOriginalListed(t *testing.T) {
	r := newTestRoot(t)
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	adapter.Register(fakeForkAdapter{})
	s := r.screens[ScreenSessions].(*sessionsScreen)
	project := t.TempDir()
	s.cache.Sessions = []adapter.Session{{CLI: "fakefork", ID: "source", Title: "branch me", Cwd: project}}
	s.rebuild()
	press(t, r, "j")
	loaded := press(t, r, "f")
	if _, ok := loaded.(forkListLoadedMsg); !ok {
		t.Fatalf("f returned %#v", loaded)
	}
	r.Update(loaded)
	view := s.View(frameOf(400))
	if !containsAll(t, view, "adapter fork at the last complete turn", project, "conversation history separates") {
		t.Fatalf("confirmation missing fork details:\n%s", view)
	}
	done := press(t, r, "y")
	result, ok := done.(forkListDoneMsg)
	if !ok || result.fork.ID != "source-fork" || result.launchErr != nil || result.err != nil {
		t.Fatalf("fork result = %#v, err=%v", done, result.err)
	}
	r.Update(done)
	if s.meta(result.fork).ForkedFrom != session.Key(result.origin) {
		t.Fatalf("fork lineage was not recorded: meta=%+v key=%q cache=%v", s.cache.Meta[session.Key(result.fork)], session.Key(result.origin), s.cache.Sessions)
	}
	if !slices.ContainsFunc(s.cache.Sessions, func(sess adapter.Session) bool { return sess.ID == "source" }) {
		t.Fatal("original session disappeared after fork")
	}
}

func TestForkStrategyUsesNativeForkOnlyForDefaultProvider(t *testing.T) {
	standard := newChatTarget{cli: "claude", variant: "standard"}
	if seed, method := forkStrategy(fakeClaudeAdapter{}, adapter.Session{CLI: "claude"}, standard); seed || !strings.Contains(method, "native") {
		t.Fatalf("Claude default strategy = seed:%v method:%q", seed, method)
	}
	profile := newChatTarget{cli: "claude", variant: "work"}
	if seed, method := forkStrategy(fakeClaudeAdapter{}, adapter.Session{CLI: "claude", Account: "work"}, profile); !seed || !strings.Contains(method, "text seed") {
		t.Fatalf("Claude profile strategy = seed:%v method:%q", seed, method)
	}
}

// c on a session opens the handoff picker; enter writes the transcript file
// and launches the target with the conversation.
func TestHandoffLaunchesTheTargetWithContext(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.cache.Sessions = []adapter.Session{
		{CLI: "fakeresume", ID: "zzz", Title: "hand me off", Cwd: "/tmp"},
	}
	s.rebuild()
	press(t, r, "j") // onto the session
	openHandoff(t, r, s)

	before := s.handoff.target()
	press(t, r, "down")
	if s.handoff.target() == before {
		t.Error("↓ did not move the target")
	}
	if !s.handoff.selectTarget("fakedrv2") {
		t.Fatalf("fakedrv2 not in handoff targets = %v", s.handoffTargetIDs())
	}

	msg := press(t, r, "enter")
	got, ok := msg.(tabLaunchDoneMsg)
	if !ok {
		t.Fatalf("enter produced %#v, want tabLaunchDoneMsg", msg)
	}
	if got.cli != "fakedrv2" {
		t.Errorf("launched %q, want the picked target", got.cli)
	}
	if len(got.spec.Args) != 1 || !strings.Contains(got.spec.Args[0], "/handoff/fakeresume-zzz-") ||
		!strings.Contains(got.spec.Args[0], "Handoff from fake: hand me off") {
		t.Fatalf("launch args = %v, want the conversation naming the transcript file", got.spec.Args)
	}
	if !strings.Contains(got.spec.Args[0], "prior context") {
		t.Errorf("prompt does not carry the task: %s", got.spec.Args[0])
	}

	files, _ := filepath.Glob(filepath.Join(config.Home(), "handoff", "fakeresume-zzz-*.md"))
	if len(files) != 1 {
		t.Fatalf("context files = %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("context file not written: %v", err)
	}
	if !strings.Contains(string(data), "prior context") {
		t.Errorf("context file missing the conversation:\n%s", data)
	}
	if st, _ := os.Stat(files[0]); st.Mode().Perm() != 0o600 {
		t.Errorf("context file mode %v, want 0600", st.Mode().Perm())
	}
	if st := config.LoadUIState(); st.LastHandoffTarget != "fakedrv2" {
		t.Errorf("last target not remembered: %q", st.LastHandoffTarget)
	}
}

func TestHandoffEscCancels(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.cache.Sessions = []adapter.Session{{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	press(t, r, "c")
	if s.handoff == nil {
		t.Fatal("no picker to cancel — fixture sessions should support handoff")
	}
	press(t, r, "esc")
	if s.handoff != nil {
		t.Error("esc did not cancel the handoff")
	}
}

// A source that cannot produce a structured transcript says so instead of
// opening a picker that would fail on enter.
func TestHandoffRefusesUnsupportedSource(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{{CLI: "no-such-cli", ID: "x", Title: "opaque"}}
	s.rebuild()
	press(t, r, "j")
	press(t, r, "c")
	if s.handoff != nil {
		t.Fatal("picker opened for a session that cannot be read")
	}
	if !strings.Contains(s.note, "cannot be handed off") {
		t.Errorf("note = %q", s.note)
	}
}

// The handoff picker enumerates the same target list the new-chat row does:
// every registered CLI plus every variant that resolves. So a session
// started in claude can continue in (for instance) a MiniMax variant that
// also launches claude but with the provider's env set.
func TestHandoffPickerIncludesPresetTargets(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	t.Setenv("MINIMAX_API_KEY", "test-minimax-key")
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(`
[[variant]]
  cli = "claude"
  name = "minimax"
  env = [
    "ANTHROPIC_AUTH_TOKEN=$MINIMAX_API_KEY",
    "ANTHROPIC_MODEL=MiniMax-M3",
  ]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.cache.Sessions = []adapter.Session{
		{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"},
	}
	s.rebuild()
	press(t, r, "j")
	openHandoff(t, r, s)

	if s.handoff == nil {
		t.Fatal("c did not open the picker")
	}
	ids := s.handoffTargetIDs()
	if !slices.Contains(ids, "preset:minimax") {
		t.Fatalf("picker targets = %v, want preset:minimax", ids)
	}
	if !slices.Contains(ids, "fakedrv2") {
		t.Errorf("plain vendor targets missing: %v", ids)
	}
}

// Picking preset:minimax in the handoff picker launches the Claude binary
// with the variant's resolved env, and primes it to read the rendered
// conversation file — the same context-carrying launch the source CLI
// would do, just in another provider.
func TestHandoffToPresetLaunchesClaudeWithPresetEnv(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	t.Setenv("MINIMAX_API_KEY", "test-minimax-key")
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(`
[[variant]]
  cli = "claude"
  name = "minimax"
  env = [
    "ANTHROPIC_AUTH_TOKEN=$MINIMAX_API_KEY",
    "ANTHROPIC_MODEL=MiniMax-M3",
  ]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.cache.Sessions = []adapter.Session{
		{CLI: "fakeresume", ID: "zzz", Title: "hand me off", Cwd: "/tmp"},
	}
	s.rebuild()
	press(t, r, "j")
	openHandoff(t, r, s)
	if s.handoff == nil {
		t.Fatal("c did not open the handoff picker")
	}
	if !s.handoff.selectTarget("preset:minimax") {
		t.Fatalf("picker targets = %v, want preset:minimax", s.handoffTargetIDs())
	}

	msg := press(t, r, "enter")
	got, ok := msg.(tabLaunchDoneMsg)
	if !ok {
		t.Fatalf("enter produced %#v, want tabLaunchDoneMsg", msg)
	}
	if got.cli != "claude" {
		t.Errorf("launched %q, want claude", got.cli)
	}
	if got.spec.Cmd == "" || len(got.spec.Args) == 0 ||
		!strings.Contains(got.spec.Args[0], "/handoff/fakeresume-zzz-") {
		t.Errorf("launch spec = %+v, want a claude binary primed with the context file", got.spec)
	}
	joined := strings.Join(got.env, "\n")
	if !strings.Contains(joined, "ANTHROPIC_AUTH_TOKEN=test-minimax-key") ||
		!strings.Contains(joined, "ANTHROPIC_MODEL=MiniMax-M3") {
		t.Errorf("launch environment = %v, want the resolved MiniMax preset env", got.env)
	}
}

// e opens a destination picker. With cwd pointed at a temp dir, enter
// writes the markdown to that dir under the configured filename, and the
// directory is auto-created when it didn't yet exist.
func TestExportPickerWritesToChosenDirectory(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{
		{CLI: "fakeresume", ID: "zzz", Title: "fix pricing", Cwd: "/tmp"},
	}
	s.costs = map[string]float64{"fakeresume/zzz": 1.23}
	s.rebuild()
	press(t, r, "j")

	press(t, r, "e")
	if s.exportPicker == nil {
		t.Fatal("e did not open the picker")
	}

	want := filepath.Join(t.TempDir(), "reports")
	s.exportPicker.cwd = want
	s.exportPicker.filename = "fix-pricing.md"

	msg := press(t, r, "enter")
	got, ok := msg.(exportDoneMsg)
	if !ok {
		t.Fatalf("enter produced %#v, want exportDoneMsg", msg)
	}
	if got.err != nil {
		t.Fatalf("export errored: %v", got.err)
	}
	if !strings.HasPrefix(got.path, want) || filepath.Base(got.path) != "fix-pricing.md" {
		t.Errorf("exported to %q, want under %q named fix-pricing.md", got.path, want)
	}
	data, err := os.ReadFile(got.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "fix pricing") {
		t.Errorf("exported markdown missing title:\n%s", data)
	}
	if !strings.Contains(string(data), "- cost: $1.23") {
		t.Errorf("exported markdown missing cost:\n%s", data)
	}
}

// Pressing esc on the picker dismisses it without writing anything.
func TestExportPickerEscCancels(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{{CLI: "fakeresume", ID: "x", Title: "x", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	press(t, r, "e")
	if s.exportPicker == nil {
		t.Fatal("e did not open the picker")
	}
	press(t, r, "esc")
	if s.exportPicker != nil {
		t.Error("esc did not dismiss the picker")
	}
}

// The picker opens at the working directory with a `..` parent row regardless of what
// the user's home contains, and the numbered shortcut jumplist is set
// up before any user keypress.
func TestExportPickerOpensAtHomeWithParentRow(t *testing.T) {
	home := hermeticHome(t)
	if err := os.MkdirAll(filepath.Join(home, "Documents"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{{CLI: "fakeresume", ID: "x", Title: "x", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	press(t, r, "e")
	if s.exportPicker == nil {
		t.Fatal("e did not open the picker")
	}
	wd, _ := os.Getwd()
	if s.exportPicker.cwd != wd {
		t.Errorf("picker cwd = %q, want the working dir %q", s.exportPicker.cwd, wd)
	}
	if len(s.exportPicker.help) != 4 {
		t.Errorf("expected 4 shortcuts, got %d", len(s.exportPicker.help))
	}
	// Pretend the async ReadDir landed: send the message manually.
	rows := []exportPickerRow{{name: "../", isDir: true}, {name: "Documents/", isDir: true}}
	r.Update(exportPickerDirMsg{dir: s.exportPicker.cwd, rows: rows})
	if len(s.exportPicker.rows) != 2 || s.exportPicker.rows[0].name != "../" {
		t.Errorf("rows = %+v, want a ../ parent first", s.exportPicker.rows)
	}
	if s.exportPicker.filename == "" {
		t.Error("default filename should be populated from export.Filename")
	}
}

func TestAccountPickerOpensAndSwitches(t *testing.T) {
	r := newTestRoot(t)
	t.Setenv("PATH", t.TempDir())
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Reset([]adapter.Adapter{&antigravity.Adapter{Home: t.TempDir()}})
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Add(variant.Variant{CLI: "antigravity", Name: "acc1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Add(variant.Variant{CLI: "antigravity", Name: "acc2"}); err != nil {
		t.Fatal(err)
	}
	if err := vs.Switch("antigravity", "acc1"); err != nil {
		t.Fatal(err)
	}

	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = loadNewChatTargets()
	s.rebuild()

	if press(t, r, "@") == nil || s.accountPicker != nil {
		t.Fatal("@ must load profiles in a command, not in Update")
	}
	r.Update(press(t, r, "@"))
	if s.accountPicker == nil {
		t.Fatal("@ did not open the account picker")
	}
	if !s.accountPicker.list.selectTarget("antigravity@acc1") {
		t.Fatalf("no antigravity@acc1 in %+v", s.accountPicker.list.rows)
	}

	// Rotate key 'r': the switch happens in the command, not in Update.
	msg := press(t, r, "r")
	r.Update(msg)
	if s.accountPicker == nil {
		t.Fatal("rotate closed the picker")
	}
	vs, _ = variant.Load()
	if v, _ := vs.Find("antigravity", "acc2"); !v.Default {
		t.Error("acc2 did not become the default after a rotate from acc1")
	}

	if p := s.accountPicker.list.find("antigravity@acc2"); p == nil || !p.Default {
		t.Error("the open picker does not show the new default")
	}

	r.Update(press(t, r, "enter"))
	if s.accountPicker != nil {
		t.Error("enter did not dismiss the picker")
	}
}

func TestAccountPickerEscCancels(t *testing.T) {
	r := newTestRoot(t)
	t.Setenv("PATH", t.TempDir())
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Reset([]adapter.Adapter{&antigravity.Adapter{Home: t.TempDir()}})
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Add(variant.Variant{CLI: "antigravity", Name: "acc1"}); err != nil {
		t.Fatal(err)
	}

	s := r.screens[ScreenSessions].(*sessionsScreen)
	r.Update(press(t, r, "@"))
	if s.accountPicker == nil {
		t.Fatal("@ did not open the account picker")
	}
	press(t, r, "esc")
	if s.accountPicker != nil {
		t.Error("esc did not dismiss the account picker")
	}
}

// A page or wheel step near an end must still reach the last or first row,
// not refuse to move because the full step would overshoot.
func TestPageAndWheelReachTheEnds(t *testing.T) {
	s := newTestSessions(t)
	s.rebuild()
	last := len(s.rows) - 1
	for last >= 0 && s.rows[last].isHeader {
		last--
	}
	s.moveCursor(1000)
	if s.cursor != last {
		t.Errorf("a step past the end landed on row %d, want the last row %d", s.cursor, last)
	}
	s.moveCursor(-1000)
	if s.rows[s.cursor].isHeader || s.cursor > 1 {
		t.Errorf("a step past the top landed on row %d", s.cursor)
	}
	s.cursor = last
	s.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if s.cursor != last {
		t.Errorf("wheel at the end moved to %d", s.cursor)
	}
}

func TestWheelLeavesTheSelectionUnderAPrompt(t *testing.T) {
	s := newTestSessions(t)
	s.rebuild()
	s.moveCursor(1)
	before := s.cursor
	s.confirmTrash = true
	s.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if s.cursor != before {
		t.Errorf("wheel moved the list from %d to %d under the trash prompt", before, s.cursor)
	}
}

func TestExportPickerWheelOnAnEmptyListKeepsAValidIndex(t *testing.T) {
	s := newTestSessions(t)
	s.exportPicker = &exportPickerState{}
	s.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if s.exportPicker.idx != 0 {
		t.Errorf("idx = %d on an empty listing", s.exportPicker.idx)
	}
}

// Each save carries only the edits since the one before it, so saves that run
// out of order must still all land, in the order they were made.
func TestSavesLandInOrderWhenRunOutOfOrder(t *testing.T) {
	s := newTestSessions(t)
	a, b := session.Key(s.cache.Sessions[0]), session.Key(s.cache.Sessions[1])

	s.cache.Meta[a] = &session.SessionMeta{Pinned: true}
	pinA := s.saveCmd()
	s.cache.Meta[b] = &session.SessionMeta{Pinned: true}
	pinB := s.saveCmd()
	s.cache.Meta[a] = &session.SessionMeta{}
	unpinA := s.saveCmd()

	unpinA()
	pinB()
	pinA()

	disk, err := session.Load(config.SessionCachePath())
	if err != nil {
		t.Fatal(err)
	}
	if m := disk.Meta[b]; m == nil || !m.Pinned {
		t.Errorf("pin of %s was lost", b)
	}
	if m := disk.Meta[a]; m != nil && m.Pinned {
		t.Errorf("%s is pinned on disk; the later unpin was applied first and overwritten", a)
	}
}

// A save that fails must not lose its edit: the next save carries it.
func TestFailedSaveIsCarriedByTheNext(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	s := newTestSessions(t)
	a, b := session.Key(s.cache.Sessions[0]), session.Key(s.cache.Sessions[1])
	dir := filepath.Dir(config.SessionCachePath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(config.SessionCachePath() + ".lock")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	s.cache.Meta[a] = &session.SessionMeta{Pinned: true}
	if msg := s.saveCmd()(); msg == nil {
		t.Fatal("a failed save reported nothing")
	} else if _, ok := msg.(cacheSaveFailedMsg); !ok {
		t.Fatalf("msg = %T", msg)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s.cache.Meta[b] = &session.SessionMeta{Pinned: true}
	if msg := s.saveCmd()(); msg != nil {
		t.Fatalf("second save: %v", msg)
	}
	disk, err := session.Load(config.SessionCachePath())
	if err != nil {
		t.Fatal(err)
	}
	if m := disk.Meta[a]; m == nil || !m.Pinned {
		t.Errorf("the failed save's pin of %s was lost", a)
	}
}

func TestHandoffLoadErrorStopsTheSpinner(t *testing.T) {
	s := newTestSessions(t)
	s.handoff = &handoffState{loaded: true, loadErr: errors.New("unreadable")}
	if _, cmd := s.Update(s.spin.Tick()); cmd != nil {
		t.Error("spinner keeps ticking under a handoff that failed to load")
	}
}

func TestExportPickerEnteringADirStartsAtTheTop(t *testing.T) {
	s := newTestSessions(t)
	s.exportPicker = &exportPickerState{idx: 5}
	_ = s.runPickerLoad(t.TempDir())
	if s.exportPicker.idx != 0 {
		t.Errorf("idx = %d after entering a directory", s.exportPicker.idx)
	}
}

func TestNewChatFollowsDefaultAndSwitchSyncsBackend(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	t.Setenv("QWEN_API_KEY", "test-qwen-key")
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte(`
[[variant]]
  cli = "claude"
  name = "qwen"
  default = true
  env = ["ANTHROPIC_AUTH_TOKEN=$QWEN_API_KEY"]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := r.screens[ScreenSessions].(*sessionsScreen)
	// When claude is the first CLI and no saved backend exists, defaultNewChatBackend
	// selects claude's active default variant (qwen) instead of standard.
	var claudeFirst []newChatTarget
	for _, tg := range loadNewChatTargets() {
		if tg.cli == "claude" {
			claudeFirst = append(claudeFirst, tg)
		}
	}
	s.newChatTargets = claudeFirst
	s.newChatBackend = s.defaultNewChatBackend()
	if s.newChatBackend != "preset:qwen" {
		t.Fatalf("newChatBackend = %q, want preset:qwen (the default variant)", s.newChatBackend)
	}

	t.Setenv("PATH", t.TempDir())
	// Switching via @ updates newChatBackend to the chosen variant.
	r.Update(press(t, r, "@"))
	if s.accountPicker == nil {
		t.Fatal("account picker did not open")
	}
	s.accountPicker.list.selectTarget("claude@standard")
	r.Update(press(t, r, "enter"))
	if s.newChatBackend != "claude" {
		t.Errorf("after switching to standard, newChatBackend = %q, want claude", s.newChatBackend)
	}
}

func newSessionsScreen(t *Theme) *sessionsScreen {
	cache, _ := session.Load(config.SessionCachePath())
	return newSessionsScreenWith(t, cache)
}

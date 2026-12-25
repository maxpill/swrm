// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/loop"
	"github.com/maxpill/swrm/internal/store"
)

func wheel(b tea.MouseButton) tea.MouseMsg {
	return tea.MouseMsg{X: 5, Y: 5, Button: b, Action: tea.MouseActionPress}
}

func TestHelpSwallowsTheMouse(t *testing.T) {
	registerFakeAdapter()
	r := newTestRoot(t)
	r.Update(tea.WindowSizeMsg{Width: wideWidth, Height: testHeight})
	s := r.screens[ScreenSessions].(*sessionsScreen)
	press(t, r, "?")
	at := s.cursor
	for y := range testHeight {
		for range 2 {
			r.Update(tea.MouseMsg{X: 5, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		}
		if s.cursor != at || s.reader != nil {
			t.Fatalf("a click at line %d reached the list behind the help", y)
		}
	}
}

// Only the body is the list's: the header, the blank lines and the footer are not.
func TestClicksOnTheHeaderAndFooterDoNothing(t *testing.T) {
	registerFakeAdapter()
	s := newTestSessions(t)
	s.width, s.height = wideWidth, testHeight
	s.cursor = firstSessionRow(s)
	for _, y := range []int{-2, -1, testHeight - chromeHeight, testHeight - headerHeight - 1} {
		for _, x := range []int{5, wideWidth - 5} {
			if s.click(x, y); s.reader != nil {
				t.Fatalf("a click at %d,%d opened the reader", x, y)
			}
		}
	}
	if s.click(wideWidth-5, 3); s.reader == nil {
		t.Error("a click on the conversation did not open it")
	}
}

// bubbletea cuts a line wider than the terminal without a sign.
func TestNoLineIsWiderThanTheTerminal(t *testing.T) {
	long := strings.Repeat("a/long/path/segment ", 12) + "THE-END"
	sessions := func(set func(s *sessionsScreen)) func(*testing.T, *root) {
		return func(_ *testing.T, r *root) { set(r.screens[ScreenSessions].(*sessionsScreen)) }
	}
	sync := func(msg tea.Msg) func(*testing.T, *root) {
		return func(_ *testing.T, r *root) {
			r.active = ScreenSync
			r.screens[ScreenSync].Update(msg)
		}
	}
	states := map[string]struct {
		set  func(*testing.T, *root)
		want string // the end of the text, when it has to be readable
	}{
		"nothing matches": {sessions(func(s *sessionsScreen) { s.filter.SetValue(long); s.rebuild() }), "THE-END"},
		"empty project":   {sessions(func(s *sessionsScreen) { s.scope = "/" + long; s.rebuild() }), "shows all"},
		"export error": {sessions(func(s *sessionsScreen) {
			s.exportPicker = &exportPickerState{cwd: "/x", filename: long, err: "open " + long, rows: make([]exportPickerRow, 50)}
		}), "THE-END"},
		"tagging": {sessions(func(s *sessionsScreen) { s.tagging = true; s.tag.SetValue(long) }), ""},
		"trash confirm": {sessions(func(s *sessionsScreen) {
			s.confirmTrash = true
			s.trashTarget = adapter.Session{CLI: "antigravity", Title: long}
		}), "[y/n]"},
		"sync plan":   {sync(syncPlanMsg{straightforward: []string{long}}), "THE-END"},
		"sync note":   {sync(syncPlanMsg{notes: []string{long}}), "THE-END"},
		"sync failed": {sync(syncPlanMsg{err: fmt.Errorf("%s", long)}), "THE-END"},
		"sync report": {sync(syncApplyDoneMsg{lines: []string{long}, errs: []error{fmt.Errorf("%s", long)}}), "THE-END"},
		"stats failed": {func(_ *testing.T, r *root) {
			r.active = ScreenStats
			r.screens[ScreenStats].(*statsScreen).err = fmt.Errorf("%s", long)
		}, "THE-END"},
		"loop": {func(_ *testing.T, r *root) {
			r.active = ScreenLoop
			s := r.screens[ScreenLoop].(*loopScreen)
			s.now = func() time.Time { return fixtureTime }
			loops := fixtureLoops()
			loops[0].ID, loops[0].Dir, loops[0].Prompt, loops[0].Status.Agents[2].Note = long, long, long, long
			loops[0].Agents[0].Name = long
			live := [][]loop.Line{{{Text: long}, {Call: &loop.Call{Name: long, Summary: long}}}}
			s.applyRead(loopsMsg{gen: s.gen, loops: loops, of: long, rounds: []loop.Round{{Agent: "codex", N: 1, Answer: long}}, live: live})
			s.err = long
		}, "THE-END"},
		"loop rounds": {func(_ *testing.T, r *root) {
			r.active = ScreenLoop
			s := r.screens[ScreenLoop].(*loopScreen)
			loops := fixtureLoops()
			loops[0].Agents[0].Dir = long
			rounds := []loop.Round{{Agent: "claude@work", N: 11, Error: long}, {Agent: "claude@work", N: 12, Took: time.Second, Answer: long}}
			s.applyRead(loopsMsg{gen: s.gen, loops: loops, of: loops[0].ID, rounds: rounds})
			s.inRounds, s.round = true, 12
		}, ""},
		"loop question": {func(_ *testing.T, r *root) {
			r.active = ScreenLoop
			s := r.screens[ScreenLoop].(*loopScreen)
			loops := fixtureLoops()
			s.applyRead(loopsMsg{gen: s.gen, loops: loops})
			s.askDelete(loopUntakenMsg{id: loops[2].ID, agents: []string{long}})
		}, "THE-END"},
		"loop form": {func(_ *testing.T, r *root) {
			r.active = ScreenLoop
			s := r.screens[ScreenLoop].(*loopScreen)
			s.draft = long
			s.Update(fixtureLoopForm())
			s.form.err = long
		}, "THE-END"},
		"sync off": {func(_ *testing.T, r *root) { r.syncState, r.syncOffReason = syncOff, long }, ""},
		"form": {func(_ *testing.T, r *root) {
			r.active = ScreenManage
			m := r.screens[ScreenManage].(*manageScreen)
			m.buildMcpEditForm("x", store.MCPDef{Command: "npx", URL: long})
			m.form.err = long
		}, "THE-END"},
	}
	for tab := range manageTabCount {
		if tab == tabCLIs {
			continue // draws the clis list, never an empty hint
		}
		hint := strings.Fields(tab.emptyHint())
		states["empty "+tab.String()] = struct {
			set  func(*testing.T, *root)
			want string
		}{func(_ *testing.T, r *root) {
			r.active = ScreenManage
			r.screens[ScreenManage].(*manageScreen).tab = tab
		}, hint[len(hint)-1]}
	}
	for name, tc := range states {
		for _, width := range []int{40, narrowWidth, 100, wideWidth} {
			r := newTestRoot(t)
			r.Update(tea.WindowSizeMsg{Width: width, Height: 40})
			tc.set(t, r)
			view := ansi.Strip(r.View())
			lines := strings.Split(view, "\n")
			if len(lines) > 40 {
				t.Errorf("%s: %d lines in a 40-line terminal", name, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > width {
					t.Errorf("%s: a line is %d wide at %d columns: %.90q", name, w, width, l)
				}
			}
			if width >= narrowWidth && !strings.Contains(strings.Join(strings.Fields(view), " "), tc.want) {
				t.Errorf("%s at %d columns: %q is not on screen:\n%s", name, width, tc.want, view)
			}
		}
	}
}

func TestHelpColumnsFitTheTerminal(t *testing.T) {
	r := newTestRoot(t)
	r.Update(tea.WindowSizeMsg{Width: narrowWidth, Height: testHeight})
	for _, l := range strings.Split(r.helpBody(), "\n") {
		if w := ansi.StringWidth(l); w > narrowWidth {
			t.Errorf("a help line is %d wide at %d columns: %q", w, narrowWidth, ansi.Strip(l))
		}
	}
}

func TestWheelScrollsStatsSyncAndManage(t *testing.T) {
	st := statsFixture(t)
	sy := syncPlanFixture()
	m := newTestManage(t)
	for i := range 40 {
		m.items[tabSkills] = append(m.items[tabSkills], manageItem{name: fmt.Sprintf("skill-%02d", i)})
	}
	for _, tc := range []struct {
		s    Screen
		last string
	}{{st, "the last line"}, {sy, "the last action"}, {m, "skill-39"}} {
		f := frameOf(wideWidth)
		top := tc.s.View(f)
		if strings.Contains(top, tc.last) {
			t.Fatalf("screen %d fits its frame; the test proves nothing", tc.s.ID())
		}
		for range 30 {
			tc.s.Update(wheel(tea.MouseButtonWheelDown))
		}
		if v := tc.s.View(f); !strings.Contains(v, tc.last) {
			t.Errorf("screen %d: the wheel did not reach %q:\n%s", tc.s.ID(), tc.last, ansi.Strip(v))
		}
		for range 30 {
			tc.s.Update(wheel(tea.MouseButtonWheelUp))
		}
		if v := tc.s.View(f); v != top {
			t.Errorf("screen %d: the wheel did not come back to the top:\n%s", tc.s.ID(), ansi.Strip(v))
		}
	}

	m.confirmRemove, m.confirmName = true, "skill-00"
	if m.Update(wheel(tea.MouseButtonWheelDown)); m.cursor != 0 {
		t.Error("the wheel moved the list under the remove prompt")
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// tallScreen draws more lines than any frame holds.
type tallScreen struct{ lines int }

func (tallScreen) ID() ScreenID { return ScreenStats }

func (tallScreen) Init() tea.Cmd { return nil }

func (s tallScreen) Update(tea.Msg) (Screen, tea.Cmd) { return s, nil }

func (tallScreen) Keys() []key.Binding { return nil }

func (tallScreen) Capturing() bool { return false }

func (tallScreen) Status() string { return "" }

func (s tallScreen) View(Frame) string {
	rows := make([]string, s.lines)
	for i := range rows {
		rows[i] = "row"
	}
	return strings.Join(rows, "\n")
}

// A body taller than the frame is clipped to it, or the terminal keeps the last rows and the header scrolls off.
func TestRootClipsATallBodyToTheFrame(t *testing.T) {
	r := newTestRoot(t)
	r.screens[ScreenStats] = tallScreen{lines: 60}
	r.active = ScreenStats
	out := r.View()
	lines := strings.Split(out, "\n")
	if len(lines) != r.height {
		t.Fatalf("root view is %d lines in a %d-line terminal", len(lines), r.height)
	}
	if !strings.Contains(ansi.Strip(lines[0]), "stats") {
		t.Errorf("first line %q is not the header", ansi.Strip(lines[0]))
	}
}

func helps(keys []key.Binding) string {
	var parts []string
	for _, k := range keys {
		parts = append(parts, k.Help().Key+" "+k.Help().Desc)
	}
	return strings.Join(parts, " · ")
}

// Help is a reference: it lists every key, not the ones that happen to work
// on the row the cursor is on.
func TestHelpListsEverySessionKeyFromTheNewChatRow(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)
	if !s.onNewChat() {
		t.Fatal("cursor is not on the new-chat row")
	}
	body := ansi.Strip(r.helpBody())
	for _, want := range []string{"fork in new tab", "trash", "export md", "continue in", "backend", "resume"} {
		if !strings.Contains(body, want) {
			t.Errorf("help misses %q", want)
		}
	}
}

func TestAsyncResultsReachScreensThatAreNotActive(t *testing.T) {
	r := newTestRoot(t)
	sess := r.screens[ScreenSessions].(*sessionsScreen)
	stats := r.screens[ScreenStats].(*statsScreen)
	sess.scanning = 1
	stats.busy = true

	press(t, r, "3") // away from both
	r.Update(scanResultMsg{pending: 0})
	r.Update(statsMsg{rng: stats.rng})

	if sess.scanning != 0 {
		t.Errorf("scan result lost while away: scanning = %d", sess.scanning)
	}
	if stats.busy {
		t.Error("stats result lost while away: still busy")
	}
}

func TestFourJumpsToSync(t *testing.T) {
	r := newTestRoot(t)
	press(t, r, "4")
	if r.active != ScreenSync {
		t.Errorf("key 4 → screen %v, want sync", r.active)
	}
}

func TestModalsCaptureKeys(t *testing.T) {
	s := newTestSessions(t)
	for name, set := range map[string]func(){
		"export":  func() { s.exportPicker = &exportPickerState{} },
		"handoff": func() { s.handoff = &handoffState{} },
		"account": func() { s.accountPicker = &accountPickerState{} },
		"trash":   func() { s.confirmTrash = true },
		"fork":    func() { s.reader = &reader{confirmFork: true} },
	} {
		s.exportPicker, s.handoff, s.accountPicker, s.confirmTrash, s.reader = nil, nil, nil, false, nil
		set()
		if !s.Capturing() {
			t.Errorf("%s modal open but Capturing() is false", name)
		}
	}
}

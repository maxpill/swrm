// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/store"
)

func TestSyncScreenInitializesAndScans(t *testing.T) {
	theme := NewTheme()
	s := newSyncScreen(theme)

	if s.ID() != ScreenSync {
		t.Errorf("ID = %v, want ScreenSync", s.ID())
	}
	if s.Capturing() {
		t.Error("syncScreen should not capture text input")
	}

	cmd := s.Init()
	if cmd == nil {
		t.Fatal("Init() returned nil cmd")
	}
	if s.phase != phaseScanning {
		t.Errorf("phase = %v, want phaseScanning", s.phase)
	}

	// Deliver syncPlanMsg with 1 pending item
	mockPending := []store.Adoptable{
		{
			CLI:  "claude",
			Kind: "mcp",
			Name: "tavily",
		},
	}
	next, _ := s.Update(syncPlanMsg{
		gen:             s.scanGen,
		straightforward: []string{"Rules distribution", "Skills management"},
		pending:         mockPending,
	})
	s = next.(*syncScreen)

	if s.phase != phaseQuestions {
		t.Errorf("phase = %v, want phaseQuestions", s.phase)
	}
	if len(s.questions) != 1 {
		t.Fatalf("expected 1 question, got %d", len(s.questions))
	}
	if s.questions[0].item.Name != "tavily" {
		t.Errorf("question item name = %q, want tavily", s.questions[0].item.Name)
	}
}

func TestSyncScreenWalkthroughQuestions(t *testing.T) {
	theme := NewTheme()
	s := newSyncScreen(theme)

	mockPending := []store.Adoptable{
		{CLI: "claude", Kind: "mcp", Name: "tavily"},
		{CLI: "codex", Kind: "skill", Name: "helper"},
	}
	next, _ := s.Update(syncPlanMsg{
		straightforward: []string{"Rules distribution"},
		pending:         mockPending,
	})
	s = next.(*syncScreen)

	// Question 1: Answer 'y' (Adopt)
	next, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	s = next.(*syncScreen)

	if s.qIdx != 1 {
		t.Errorf("qIdx = %d, want 1", s.qIdx)
	}
	if s.questions[0].choice != choiceAdopt {
		t.Errorf("q0 choice = %v, want choiceAdopt", s.questions[0].choice)
	}

	// Question 2: Answer 'n' (Keep local)
	next, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	s = next.(*syncScreen)

	// All questions answered -> moves to phaseReady
	if s.phase != phaseReady {
		t.Errorf("phase = %v, want phaseReady", s.phase)
	}
	if s.questions[1].choice != choiceKeepLocal {
		t.Errorf("q1 choice = %v, want choiceKeepLocal", s.questions[1].choice)
	}

	// Check selected adoptions: should only include tavily
	adoptions := s.selectedAdoptions()
	if len(adoptions) != 1 || adoptions[0].Name != "tavily" {
		t.Errorf("selectedAdoptions = %+v, want only tavily", adoptions)
	}
}

func TestSyncScreenAdoptAllAndSkipAllKeys(t *testing.T) {
	theme := NewTheme()
	s := newSyncScreen(theme)

	mockPending := []store.Adoptable{
		{CLI: "claude", Kind: "mcp", Name: "item1"},
		{CLI: "codex", Kind: "mcp", Name: "item2"},
		{CLI: "opencode", Kind: "skill", Name: "item3"},
	}
	next, _ := s.Update(syncPlanMsg{
		straightforward: []string{"Rules distribution"},
		pending:         mockPending,
	})
	s = next.(*syncScreen)

	// Press 'a' (Adopt all)
	next, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	s = next.(*syncScreen)

	if s.phase != phaseReady {
		t.Errorf("phase = %v, want phaseReady", s.phase)
	}
	adoptions := s.selectedAdoptions()
	if len(adoptions) != 3 {
		t.Errorf("expected 3 adoptions, got %d", len(adoptions))
	}
}

func TestSyncScreenApplyExecutionAndDoneView(t *testing.T) {
	theme := NewTheme()
	s := newSyncScreen(theme)

	next, _ := s.Update(syncPlanMsg{
		straightforward: []string{"Rules distribution to 4 CLIs"},
		pending:         nil,
	})
	s = next.(*syncScreen)

	if s.phase != phaseReady {
		t.Errorf("phase = %v, want phaseReady", s.phase)
	}

	// Press 'enter' to apply
	next, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	s = next.(*syncScreen)

	if s.phase != phaseApplying {
		t.Errorf("phase = %v, want phaseApplying", s.phase)
	}
	if cmd == nil {
		t.Fatal("expected applySyncPlanCmd, got nil")
	}

	// Deliver syncApplyDoneMsg
	next, _ = s.Update(syncApplyDoneMsg{
		lines: []string{"claude rules -> CLAUDE.md", "codex rules -> AGENTS.md"},
	})
	s = next.(*syncScreen)

	if s.phase != phaseDone {
		t.Errorf("phase = %v, want phaseDone", s.phase)
	}

	// Verify View output contains success text
	frame := Frame{Width: 80, Height: 24, T: theme}
	view := s.View(frame)
	if !strings.Contains(view, "Synchronization completed successfully") {
		t.Errorf("View missing success text: %s", view)
	}
}

func TestSyncScreenKeys(t *testing.T) {
	theme := NewTheme()
	s := newSyncScreen(theme)

	s.phase = phaseQuestions
	keys := s.Keys()
	if len(keys) == 0 {
		t.Error("expected non-empty keys for phaseQuestions")
	}

	s.phase = phaseReady
	keys = s.Keys()
	foundApply := false
	for _, k := range keys {
		if key.Matches(tea.KeyMsg{Type: tea.KeyEnter}, k) {
			foundApply = true
		}
	}
	if !foundApply {
		t.Error("phaseReady keys should contain enter keybinding")
	}
}

func TestSyncPlanEscLeavesAndLeftReturnsToTheQuestions(t *testing.T) {
	s := newSyncScreen(NewTheme())
	s.Update(syncPlanMsg{pending: []store.Adoptable{{CLI: "claude", Kind: "mcp", Name: "a"}, {CLI: "claude", Kind: "mcp", Name: "b"}}})
	s.Update(keyMsg("esc"))
	if s.phase != phaseReady {
		t.Fatalf("esc in the questions left phase %v, want the plan", s.phase)
	}
	if !hasKey(s.Keys(), "left") {
		t.Error("the footer does not offer the questions")
	}
	s.Update(keyMsg("left"))
	if s.phase != phaseQuestions || s.qIdx != 1 {
		t.Fatalf("← left phase %v on question %d, want the last question", s.phase, s.qIdx)
	}
	s.Update(keyMsg("esc"))
	_, cmd := s.Update(keyMsg("esc"))
	if msg, ok := drain(cmd).(gotoScreenMsg); !ok || msg.id != ScreenSessions {
		t.Errorf("esc on the plan left phase %v, want the sessions screen", s.phase)
	}
}

func TestSyncReadyShowsScanError(t *testing.T) {
	s := newSyncScreen(NewTheme())
	s.Update(syncPlanMsg{err: errors.New("boom")})
	if !strings.Contains(s.View(frameOf(120)), "boom") {
		t.Error("scan error not rendered")
	}
	if !strings.Contains(s.Status(), "scan failed") {
		t.Errorf("status = %q", s.Status())
	}
}

func TestSyncReadyEscWithoutQuestionsGoesBack(t *testing.T) {
	s := newSyncScreen(NewTheme())
	s.Update(syncPlanMsg{})
	_, cmd := s.Update(keyMsg("esc"))
	if cmd == nil {
		t.Fatal("esc did nothing")
	}
	if _, ok := cmd().(gotoScreenMsg); !ok {
		t.Fatal("esc did not leave the screen")
	}
}

func syncPlanFixture() *syncScreen {
	s := newSyncScreen(NewTheme())
	var lines []string
	for range 30 {
		lines = append(lines, "codex rules -> AGENTS.md")
	}
	s.Update(tea.WindowSizeMsg{Width: wideWidth, Height: testHeight})
	s.Update(syncPlanMsg{straightforward: append(lines, "the last action")})
	return s
}

func TestSyncPlanFitsItsFrameAndScrolls(t *testing.T) {
	s := syncPlanFixture()
	f := frameOf(wideWidth)
	view := s.View(f)
	if n := strings.Count(view, "\n") + 1; n > f.Height {
		t.Fatalf("sync plan is %d lines in a %d-line frame", n, f.Height)
	}
	for range 5 {
		s.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if view = s.View(f); !strings.Contains(view, "the last action") {
		t.Errorf("pgdn did not reach the end of the plan:\n%s", ansi.Strip(view))
	}
}

func TestSyncDoneFitsItsFrameAndScrolls(t *testing.T) {
	s := newSyncScreen(NewTheme())
	s.Update(tea.WindowSizeMsg{Width: wideWidth, Height: testHeight})
	var lines []string
	for range 30 {
		lines = append(lines, "claude rules -> CLAUDE.md")
	}
	s.Update(syncApplyDoneMsg{lines: lines, notes: []string{"the last note"}, adopted: []store.Adoptable{{CLI: "claude", Kind: "mcp", Name: "x"}}})
	f := frameOf(wideWidth)
	view := s.View(f)
	if n := strings.Count(view, "\n") + 1; n > f.Height {
		t.Fatalf("sync report is %d lines in a %d-line frame", n, f.Height)
	}
	for range 5 {
		s.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if view = s.View(f); !strings.Contains(view, "the last note") {
		t.Errorf("pgdn did not reach the end of the report:\n%s", ansi.Strip(view))
	}
}

// A stuck scan must not hold the Sync screen: esc stops it, and its late result is dropped.
func TestSyncScanStopsOnEsc(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	reg, err := adapter.NewRegistry(hangAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	s := newSyncScreen(NewTheme())
	s.registry = reg
	cmd := s.Init()
	done := make(chan []tea.Msg, 1)
	go func() { done <- collectMsgs(cmd) }()
	s.Update(keyMsg("esc"))
	if s.phase == phaseScanning {
		t.Fatal("esc did not stop the scan")
	}
	var msgs []tea.Msg
	select {
	case msgs = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the scan kept running after esc")
	}
	phase := s.phase
	for _, m := range msgs {
		s.Update(m)
	}
	if s.phase != phase {
		t.Errorf("the cancelled scan's result moved the screen to phase %v", s.phase)
	}
	if !strings.Contains(s.View(frameOf(wideWidth)), "cancelled") {
		t.Error("the screen does not say the scan was cancelled")
	}
	s.Update(keyMsg("r"))
	if s.phase != phaseScanning {
		t.Error("r did not scan again")
	}
	s.stopScan()
}

func TestSyncDoesNotAdoptUnlessAsked(t *testing.T) {
	s := newSyncScreen(NewTheme())
	next, _ := s.Update(syncPlanMsg{pending: []store.Adoptable{{CLI: "claude", Kind: "mcp", Name: "tavily"}}})
	s = next.(*syncScreen)
	next, _ = s.Update(keyMsg("esc"))
	s = next.(*syncScreen)
	if got := s.selectedAdoptions(); len(got) != 0 {
		t.Errorf("esc out of the questions adopted %+v", got)
	}
}

func TestSyncReadyShowsTheDiffsItWillApply(t *testing.T) {
	s := newSyncScreen(NewTheme())
	next, _ := s.Update(syncPlanMsg{diffs: []store.SyncDiff{{CLI: "codex", Kind: "mcp", Text: "+[mcp_servers.tavily]"}}})
	s = next.(*syncScreen)
	out := s.View(Frame{Width: 120, Height: 40, T: NewTheme()})
	if !strings.Contains(out, "mcp_servers.tavily") || !strings.Contains(out, "codex") {
		t.Errorf("plan hides its diffs:\n%s", out)
	}
}

func TestSyncReadyKeepsEveryDiffLineAndScrollsToThem(t *testing.T) {
	s := newSyncScreen(NewTheme())
	var text []string
	for i := range 60 {
		text = append(text, "+line "+strconv.Itoa(100+i))
	}
	next, _ := s.Update(syncPlanMsg{diffs: []store.SyncDiff{{CLI: "codex", Kind: "mcp", Text: strings.Join(text, "\n")}}})
	s = next.(*syncScreen)
	out := s.viewReady(Frame{Width: 80, Height: 20, T: NewTheme()})
	if !strings.Contains(out, "+line 159") || strings.Contains(out, "more lines") {
		t.Errorf("the plan cuts the diff it applies:\n%s", out)
	}
}

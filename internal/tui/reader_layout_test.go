// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
)

var wheelDown = tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress}

func TestReaderRerenderKeepsTheCursorMessage(t *testing.T) {
	s := openTestReader(t, longReaderMessages())
	r := s.reader
	r.query = "text"
	r.applyQuery()
	r.matchAt = 60
	r.jumpToMatch()
	cursor := r.cursorMsg
	if cursor < 10 {
		t.Fatalf("setup: match 60 is in message %d", cursor)
	}

	_, cmd := s.Update(keyMsg("m"))
	s.Update(drain(cmd))

	if r.cursorMsg != cursor || r.matchAt == 0 {
		t.Fatalf("toggling markdown moved to message %d (was %d), match %d", r.cursorMsg, cursor, r.matchAt)
	}
	if r.vp.YOffset < r.doc.msgLine[cursor]-r.vp.Height {
		t.Errorf("view at %d, cursor message starts at line %d", r.vp.YOffset, r.doc.msgLine[cursor])
	}
}

// relay are the ways an open transcript is laid out again.
var relay = map[string]func(s *sessionsScreen){
	"markdown": func(s *sessionsScreen) { keysTo(s, "m") },
	"rail":     func(s *sessionsScreen) { keysTo(s, "b") },
	"detail":   func(s *sessionsScreen) { keysTo(s, "t") },
	"resize": func(s *sessionsScreen) {
		s.reader.setSize(s.width-40, s.reader.height)
		s.Update(s.reader.renderCmd()())
	},
	"reload": func(s *sessionsScreen) {
		s.Update(s.reader.loaded(slices.Delete(slices.Clone(s.reader.msgs), 0, 1), nil)())
	},
}

// openLongReply is a reader in the middle of a reply that runs to many screens.
func openLongReply(t *testing.T, reply string, tools ...adapter.ToolCall) *sessionsScreen {
	t.Helper()
	s := openTestReader(t, nil)
	s.width = 140 // the rail takes columns from the text
	s.reader.setSize(s.width, 20)
	s.Update(s.reader.loaded([]adapter.Message{
		{Speaker: "You", Text: "dropped", Anchor: "u0"},
		{Speaker: "You", Text: "go", Anchor: "u1"},
		{Speaker: "Claude", Text: reply, Anchor: "a1", Tools: tools},
		{Speaker: "You", Text: "thanks", Anchor: "u2"},
		{Speaker: "Claude", Text: "Done.", Anchor: "a2"},
	}, nil)())
	return s
}

func TestRerenderKeepsTheLineOnScreen(t *testing.T) {
	output := ran("Print", false)
	output.Output = numbered(300, "output %d")
	for name, again := range relay {
		for _, tc := range []struct{ name, reply, want string }{
			{"short lines", numbered(300, "line %d"), "line 200"},
			{"one long paragraph", strings.ReplaceAll(numbered(6000, "w%d"), "\n", " "), "w3000"},
			{"tool output", "Done.", "output 150"},
		} {
			s := openLongReply(t, tc.reply, output)
			r := s.reader
			r.openCalls[callRef{2, 0}] = tc.name == "tool output"
			s.Update(r.renderCmd()())
			if tc.name == "tool output" && name == "detail" {
				r.detail = detailFull
				s.Update(r.renderCmd()())
				r.detail = detailNormal // t clears the calls opened one by one
			}
			holds := func(l string) bool {
				return slices.Contains(strings.Fields(l), strings.Fields(tc.want)[0]) && strings.Contains(l+" ", tc.want+" ")
			}
			r.vp.SetYOffset(slices.IndexFunc(r.doc.plain, holds))
			r.syncCursor()
			again(s)
			if got := r.doc.plain[r.vp.YOffset]; !holds(got) {
				t.Errorf("%s, %s: the top line is now %.60q, want the one with %q", tc.name, name, got, tc.want)
			}
		}
	}
}

// Folding what fills the screen leaves what is left of it there.
func TestFoldingStaysOnTheCall(t *testing.T) {
	long := ran("Print", false)
	long.Output = numbered(300, "output %d")
	s := openLongReply(t, numbered(300, "line %d"), long, ran("Next", false))
	r := s.reader
	r.msgs[2].Before = 2
	r.openCalls[callRef{2, 0}] = true
	s.Update(r.renderCmd()())
	r.vp.SetYOffset(slices.Index(r.doc.plain, "output 150"))
	r.syncCursor()
	if cmd := r.click(r.railCols()+10, 5); cmd != nil {
		s.Update(cmd())
	}
	if got := r.doc.plain[r.vp.YOffset]; got != "print" {
		t.Errorf("folding the call left %q at the top, want its own line", got)
	}
}

func TestRailKeyExplainsOnlyWhenThereCanBeNone(t *testing.T) {
	for _, width := range []int{wideWidth, 178} {
		s := openTestReader(t, readerFixtureMessages())
		s.reader.setSize(width, 20)
		for _, on := range []bool{false, true} {
			keysTo(s, "b")
			if r := s.reader; r.railWidth() > 0 != on || r.note != "" {
				t.Errorf("%d columns: rail on %v, want %v; note %q", width, r.railWidth() > 0, on, r.note)
			}
		}
	}
	s := openTestReader(t, readerFixtureMessages())
	s.reader.setSize(railMinWidth-1, 20)
	keysTo(s, "b")
	if !strings.Contains(s.reader.note, "columns") || s.reader.noRail {
		t.Errorf("note %q, hidden for a wider terminal: %v", s.reader.note, s.reader.noRail)
	}
}

func TestReaderGlamourLinesAreHardWrapped(t *testing.T) {
	const width = 60
	url := "https://example.com/" + strings.Repeat("a", 200)
	msgs := []adapter.Message{
		{Speaker: "Claude", Text: "see " + url + "\n\n```\n\tindented\tcode\n```", Anchor: "a1"},
		{Speaker: "You", Text: "next", Anchor: "u1"},
	}
	doc, msgLine := layOut(NewTheme(), msgs, width, false, detailNormal)
	lines := strings.Split(doc, "\n")
	for _, l := range lines {
		if ansi.StringWidth(l) > width || strings.Contains(l, "\t") {
			t.Fatalf("line of width %d in a %d-column pane: %q", ansi.StringWidth(l), width, ansi.Strip(l))
		}
	}
	if !strings.Contains(ansi.Strip(lines[msgLine[1]]), "❯ next") {
		t.Errorf("message 2 does not start at its counted line %d: %q", msgLine[1], ansi.Strip(lines[msgLine[1]]))
	}
}

func TestReaderKeyDoesNotSnapTheCursorWhenEverythingFits(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	if r.vp.TotalLineCount() > r.vp.Height {
		t.Fatalf("setup: %d lines do not fit %d rows", r.vp.TotalLineCount(), r.vp.Height)
	}
	r.cursorMsg = 2
	s.Update(keyMsg("j"))
	if r.cursorMsg != 2 {
		t.Fatalf("a key on a one-screen transcript moved the cursor to %d", r.cursorMsg)
	}
}

func TestReaderNoteClearsOnTheNextKey(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.note = "copied message 1"
	s.Update(keyMsg("j"))
	if s.reader.note != "" {
		t.Fatalf("note = %q after a key", s.reader.note)
	}
}

func TestReaderLayoutReclampsTheViewport(t *testing.T) {
	s := openTestReader(t, longReaderMessages())
	r := s.reader
	r.confirmFork = true
	r.layout()
	r.vp.GotoBottom()
	r.confirmFork = false
	r.layout()
	if r.vp.YOffset+r.vp.Height > r.vp.TotalLineCount() {
		t.Fatalf("offset %d + height %d runs past %d lines", r.vp.YOffset, r.vp.Height, r.vp.TotalLineCount())
	}
}

func TestReaderFitsTheFrame(t *testing.T) {
	var msgs []adapter.Message
	for i := 0; i < 80; i++ {
		msgs = append(msgs, adapter.Message{Speaker: "You", Text: "line", Anchor: "u" + strings.Repeat("x", i+1)})
	}
	s := openTestReader(t, msgs)
	s.Update(tea.WindowSizeMsg{Width: wideWidth, Height: 30})
	f := Frame{Width: wideWidth, Height: 30 - chromeHeight, T: s.t}
	for name, setup := range map[string]func(){
		"plain":   func() {},
		"search":  func() { s.reader.searching = true },
		"confirm": func() { s.reader.searching, s.reader.confirmFork = false, true },
	} {
		setup()
		s.reader.layout()
		if n := strings.Count(s.View(f), "\n") + 1; n > f.Height {
			t.Errorf("%s: reader is %d lines in a %d-line frame", name, n, f.Height)
		}
	}
}

func TestReaderMetaLineIsClipped(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.sess.Branch = strings.Repeat("b", 80)
	s.reader.sess.Model = "claude-opus-4-5-20251101"
	s.reader.sess.Cwd = strings.Repeat("c", 80)
	s.reader.sess.LastActiveAt = time.Now()
	out := s.reader.view(frameOf(60))
	if l := strings.Split(out, "\n")[1]; ansi.StringWidth(l) > 60 {
		t.Errorf("meta line is %d wide in a 60 column frame", ansi.StringWidth(l))
	}
}

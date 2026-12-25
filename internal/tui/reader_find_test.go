// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

func TestRerenderKeepsTheMatch(t *testing.T) {
	// Every line holds the query, so the match is told apart by its number.
	for name, again := range relay {
		s := openLongReply(t, numbered(300, "needle %d "+strings.Repeat("and more words ", 9)))
		r := s.reader
		r.query = "needle"
		r.applyQuery()
		r.matchAt = 122
		r.jumpToMatch()
		row := r.matches[r.matchAt] - r.vp.YOffset
		again(s)
		if got := r.doc.plain[r.matches[r.matchAt]]; !strings.Contains(got, "needle 122 ") {
			t.Errorf("%s: the match moved to %.20q", name, got)
		}
		if now := r.matches[r.matchAt] - r.vp.YOffset; now != row {
			t.Errorf("%s: the match went from screen row %d to %d", name, row, now)
		}
	}
}

func TestFindEnterStaysOnTheMatch(t *testing.T) {
	folded := ran("Print", false)
	folded.Output = numbered(40, "needle in output %d")
	before := []adapter.ToolCall{folded}
	s := openLongReply(t, strings.Replace(strings.Replace(numbered(300, "line %d"), "line 150\n", "needle one\n", 1), "line 170\n", "needle two\n", 1), before...)
	r := s.reader
	r.msgs[2].Before = 1
	r.vp.SetYOffset(slices.Index(r.doc.plain, "line 165"))
	r.syncCursor()
	typeFind(s, "needle")
	if len(r.matches) != 2 || r.doc.plain[r.matches[r.matchAt]] != "needle two" {
		t.Fatalf("typing landed on match %d of %d", r.matchAt, len(r.matches))
	}
	row := r.matches[r.matchAt] - r.vp.YOffset
	keysTo(s, "enter")
	if len(r.matches) != 42 || r.doc.plain[r.matches[r.matchAt]] != "needle two" {
		t.Fatalf("enter moved to match %d of %d: %q", r.matchAt, len(r.matches), r.doc.plain[r.matches[r.matchAt]])
	}
	if now := r.matches[r.matchAt] - r.vp.YOffset; now != row {
		t.Errorf("enter moved the match from screen row %d to %d", row, now)
	}
}

func TestFindSurvivesAResizeWhileTyping(t *testing.T) {
	folded := ran("Print", false)
	folded.Command = "needle in a command"
	s := openLongReply(t, numbered(300, "line %d "+strings.Repeat("and more words ", 9)), folded)
	r := s.reader
	onLine := func(l string) bool { return strings.HasPrefix(l, "line 200 ") }
	r.vp.SetYOffset(slices.IndexFunc(r.doc.plain, onLine))
	r.syncCursor()
	typeFind(s, "needle")
	relay["resize"](s)
	if len(r.matches) != 0 {
		t.Error("a resize unfolded the command before enter")
	}
	keysTo(s, "esc")
	if got := r.doc.plain[r.vp.YOffset]; !onLine(got) {
		t.Errorf("esc went back to %.20q, want line 200", got)
	}
}

func TestReaderFirstRenderJumpsToTheContentHit(t *testing.T) {
	s := openTestReader(t, nil)
	s.reader = nil
	s.query, _ = search.ParseQuery("unicode parser")
	sess := adapter.Session{CLI: "claude", ID: "abc", Cwd: "/tmp/proj"}
	s.rows = []visibleRow{{session: sess, inside: true}}
	_ = s.openReader(sess)
	r := s.reader
	if r.query != "unicode" {
		t.Fatalf("reader query = %q, want the first term (the index ANDs the tokens)", r.query)
	}
	_, cmd := s.Update(readerLoadedMsg{key: session.Key(sess), gen: r.gen, msgs: readerFixtureMessages()})
	s.Update(drain(cmd))
	if r.cursorMsg != 0 || len(r.matches) == 0 {
		t.Fatalf("first render landed on message %d with %d matches", r.cursorMsg, len(r.matches))
	}
}

func TestScrollbarStylesOneMarkPerRowNotPerMatch(t *testing.T) {
	th := NewTheme()
	matches := make([]int, 5000)
	for i := range matches {
		matches[i] = i
	}
	bar := scrollbar(th, 10000, 20, 0, matches)
	marks := 0
	for _, c := range bar {
		if strings.Contains(c, "•") || strings.Contains(c, "┃") {
			marks++
		}
	}
	if len(bar) != 20 || marks == 0 {
		t.Fatalf("bar = %q", bar)
	}
	if allocs := testing.AllocsPerRun(5, func() { scrollbar(th, 10000, 20, 0, matches) }); allocs > 200 {
		t.Errorf("%v allocations for one frame: it styles a mark per match", allocs)
	}
}

func TestReaderEscClearsTheFindBeforeClosing(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	for _, k := range append([]string{"/"}, strings.Split("unicode", "")...) {
		s.Update(keyMsg(k))
	}
	s.Update(keyMsg("enter"))
	if len(r.matches) == 0 {
		t.Fatal("setup: no matches")
	}
	s.Update(keyMsg("esc"))
	if s.reader == nil || r.query != "" || len(r.matches) != 0 {
		t.Fatalf("first esc: reader open %v, query %q, %d matches", s.reader != nil, r.query, len(r.matches))
	}
	s.Update(keyMsg("esc"))
	if s.reader != nil {
		t.Error("second esc did not close the reader")
	}
}

// The words a search hit opened on were not typed here, so one esc goes back.
func TestReaderEscLeavesASearchHitAtOnce(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.query = "unicode"
	s.reader.applyQuery()
	s.Update(keyMsg("esc"))
	if s.reader != nil {
		t.Error("esc did not close a reader opened from a search hit")
	}
}

func TestReaderFindFoldsDiacritics(t *testing.T) {
	msgs := []adapter.Message{
		{Speaker: "You", Text: "proszę usuń ten plik", Anchor: "u1"},
		{Speaker: "Claude", Text: "gotowe", Anchor: "a1"},
	}
	s := openTestReader(t, msgs)
	r := s.reader
	r.query = "usun"
	r.applyQuery()
	if len(r.matches) == 0 {
		t.Fatal("usun does not find usuń")
	}
	if !strings.Contains(shown(r), "usuń") {
		t.Errorf("match line lost its text: %q", shown(r))
	}
	r.matchAt = 0
	ln := strings.TrimPrefix(r.doc.lines[r.matches[0]], readerGutter)
	if out, inked := r.inkMatch(ln, r.query, true); !inked || !strings.Contains(ansi.Strip(out), "usuń") {
		t.Errorf("inkMatch dropped text: %q", out)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestFollowReloadsOnlyAtTheEnd(t *testing.T) {
	for _, tc := range []struct {
		name           string
		prepare        func(s *sessionsScreen)
		print          string
		reload, behind bool
	}{
		{"unchanged", func(s *sessionsScreen) {}, "1:10", false, false},
		{"changed at the end", func(s *sessionsScreen) {}, "2:20", true, false},
		{"changed further up", func(s *sessionsScreen) { s.Update(keyMsg("g")) }, "2:20", false, true},
		{"changed while the fork question is open", func(s *sessionsScreen) { s.reader.confirmFork = true }, "2:20", false, true},
		{"changed while typing a search", func(s *sessionsScreen) { s.reader.searching = true }, "2:20", false, true},
		{"changed while a load runs", func(s *sessionsScreen) { s.reader.loading = true }, "2:20", true, false},
	} {
		s := openTestReader(t, longReaderMessages())
		s.Update(keyMsg("G"))
		r := s.reader
		r.print = "1:10"
		tc.prepare(s)
		gen := r.gen
		if cmd := s.follow(readerFollowMsg{r: r, print: tc.print}); cmd == nil {
			t.Errorf("%s: the next check was not scheduled", tc.name)
		}
		if r.loading != tc.reload || r.behind != tc.behind || r.gen != gen && tc.name == "changed while a load runs" {
			t.Errorf("%s: loading %v behind %v gen %d→%d", tc.name, r.loading, r.behind, gen, r.gen)
		}
		if strings.Contains(r.status(), "new turns") != tc.behind {
			t.Errorf("%s: status %q", tc.name, ansi.Strip(r.status()))
		}
	}
}

func TestFollowStops(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	for name, msg := range map[string]readerFollowMsg{
		"another open":         {r: &reader{}, print: "2:20"},
		"no file of its own":   {r: s.reader},
		"a transcript too big": {r: s.reader, print: "2:99999999"},
	} {
		if s.follow(msg) != nil || s.reader.loading || s.reader.behind {
			t.Errorf("%s: following went on", name)
		}
	}
	s.reader = nil
	if s.follow(readerFollowMsg{r: &reader{}, print: "2:20"}) != nil {
		t.Error("followed a closed reader")
	}
}

func TestSourcePrintSeesAWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if got := sourcePrint(p); got != "" {
		t.Errorf("a missing file has print %q", got)
	}
	if err := os.WriteFile(p, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := sourcePrint(p)
	if err := os.WriteFile(p, []byte("ab"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := sourcePrint(p); before == "" || after == before {
		t.Errorf("print %q → %q", before, after)
	}
}

// A live session is reloaded every few seconds, so only what is new is rendered.
func TestReloadKeepsRenderedReplies(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(keyMsg("G"))
	r := s.reader
	r.doc.bodies = slices.Clone(r.doc.bodies)
	r.doc.bodies[1], r.doc.bodies[3] = "KEPT", "REDONE"
	fresh := slices.Clone(r.msgs)
	fresh[3].Text += " And more."
	fresh = append(fresh, adapter.Message{Speaker: "Claude", Text: "Brand new.", Anchor: "new"})
	s.Update(r.loaded(fresh, nil)())
	doc := document(r)
	if !strings.Contains(doc, "KEPT") || strings.Contains(doc, "REDONE") || !strings.Contains(doc, "Brand new.") {
		t.Errorf("want the unchanged reply reused and the rest rendered:\n%s", doc)
	}
}

func TestReloadMovesWhatSpaceOpened(t *testing.T) {
	s := openAgentReader(t, wideWidth, 30)
	r := s.reader
	keysTo(s, "g", "]", " ")
	fresh := append([]adapter.Message{{Speaker: "You", Text: "earlier", Anchor: "u0"}}, r.msgs...)
	s.Update(r.loaded(fresh, nil)())
	if doc := document(r); !strings.Contains(doc, "ok pkg1") || r.open[2] != 1 || len(r.open) != 1 {
		t.Errorf("open = %v after a turn appeared above:\n%s", r.open, doc)
	}
}

func TestQuestionMarkOpensTheReadersKeysFirst(t *testing.T) {
	r := newRoot(Options{})
	s := openTestReader(t, readerFixtureMessages())
	r.screens[ScreenSessions] = s
	r.width, r.height = wideWidth, testHeight
	if got := ansi.Strip(strings.SplitN(r.View(), "\n", 2)[0]); !strings.Contains(got, "unicode parser bug") || strings.Contains(got, "2 stats") {
		t.Errorf("the header names %q, want the open transcript instead of the tabs", got)
	}
	_, cmd := r.Update(keyMsg("?"))
	r.Update(drain(cmd))
	if !r.showHelp || !strings.HasPrefix(ansi.Strip(r.helpBody()), "reader") {
		t.Fatalf("help shown %v, body:\n%s", r.showHelp, ansi.Strip(r.helpBody()))
	}
	r.Update(keyMsg("esc"))
	if s.reader == nil || r.showHelp {
		t.Error("closing help should go back to the transcript")
	}
	r.Update(keyMsg("/"))
	if _, cmd := r.Update(keyMsg("?")); r.showHelp || s.reader.search.Value() != "?" {
		t.Errorf("? typed into find opened help (cmd %v)", cmd != nil)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/config"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

// rowsOf writes the list out one line per row: an ID, a heading or an excerpt.
func rowsOf(s *sessionsScreen) string {
	var out []string
	for _, r := range s.rows {
		switch {
		case r.isNewChat:
		case r.excerpt != nil:
			out = append(out, "  "+r.excerpt.Text)
		case r.isHeader:
			out = append(out, fmt.Sprintf("[%s %d]", r.heading, r.count))
		default:
			out = append(out, r.session.ID)
		}
	}
	return strings.Join(out, "\n")
}

func searchScreen(t *testing.T) *sessionsScreen {
	t.Helper()
	s := newTestSessions(t)
	s.cache.Meta = map[string]*session.SessionMeta{"claude/tagged": {Tags: []string{"parser"}}}
	at := func(id, title, cwd string, hours int) adapter.Session {
		return adapter.Session{CLI: "claude", ID: id, Title: title, Cwd: cwd, LastActiveAt: fixtureTime.Add(-time.Duration(hours) * time.Hour)}
	}
	s.cache.Sessions = []adapter.Session{
		at("loose", "plan a review session later", "/w/app", 1), // p…a…r…s…e…r in order, the word nowhere
		at("said", "unicode trouble", "/w/app", 2),
		at("title", "fix the parser", "/w/app", 4),
		at("tagged", "lexer work", "/w/app", 3),
		at("project", "first commit", "/w/parser", 5),
	}
	s.index = &search.Index{
		Docs:     []search.Doc{{CLI: "claude", SessionID: "said"}, {CLI: "claude", SessionID: "title"}},
		Postings: map[string][]uint32{"parser": {0, 1}},
	}
	s.rebuild()
	return s
}

// One box finds names and conversations: names lead, what was only said comes
// under its own heading, and loose letters are for when nothing else matches.
func TestSearchListsNamesThenConversations(t *testing.T) {
	s := searchScreen(t)
	s.filter.SetValue("parser")
	s.applyFilter()
	if got, want := rowsOf(s), "title\ntagged\nproject\n[In conversations 1]\nsaid\n  "; got != want {
		t.Fatalf("rows:\n%s\nwant\n%s", got, want)
	}
	s.Update(snippetsMsg{seq: s.snippetSeq, forQuery: "parser", byKey: map[string]search.Match{
		"claude/said": {Text: "the parser drops it", Spans: [][2]int{{4, 10}}}}})
	if got := rowsOf(s); !strings.HasSuffix(got, "said\n  the parser drops it") {
		t.Errorf("the excerpt is not under its session:\n%s", got)
	}
	if cur, _ := s.selected(); cur.ID != "title" {
		t.Errorf("the cursor moved to %q when the excerpts landed", cur.ID)
	}

	s.filter.SetValue("plrev")
	s.applyFilter()
	if got := rowsOf(s); got != "loose" {
		t.Errorf("letters typed out of a title found %q, want the loose match", got)
	}
}

// An excerpt that could not be read leaves no empty line behind.
func TestAMissingExcerptGivesItsLineUp(t *testing.T) {
	s := searchScreen(t)
	s.filter.SetValue("parser")
	s.applyFilter()
	s.Update(snippetsMsg{seq: s.snippetSeq, forQuery: "parser"})
	if got := rowsOf(s); !strings.HasSuffix(got, "[In conversations 1]\nsaid") {
		t.Errorf("rows:\n%s", got)
	}
}

func TestTheCursorSkipsExcerptsAndAClickOnOneSelectsItsSession(t *testing.T) {
	s := searchScreen(t)
	s.width, s.height = wideWidth, 30
	s.filter.SetValue("parser")
	s.applyFilter()
	s.Update(keyMsg("G"))
	if cur, _ := s.selected(); cur.ID != "said" {
		t.Fatalf("G landed on %q, want the last session", cur.ID)
	}
	s.Update(keyMsg("g"))
	s.click(5, len(s.rows)-1)
	if cur, _ := s.selected(); cur.ID != "said" {
		t.Errorf("a click on the excerpt selected %q", cur.ID)
	}
	s.click(5, len(s.rows)-3)
	if cur, _ := s.selected(); cur.ID != "said" {
		t.Errorf("a click on the heading moved the cursor to %q", cur.ID)
	}
}

// The index is loaded while you type, not on a key nobody finds.
func TestOpeningTheSearchLoadsTheIndexOnce(t *testing.T) {
	s := newTestSessions(t)
	if _, cmd := s.Update(keyMsg("/")); cmd == nil || !s.indexing {
		t.Fatal("opening the search did not start loading the index")
	}
	if !strings.Contains(s.Status(), "reading conversations") {
		t.Errorf("status = %q", s.Status())
	}
	if got := s.View(frameOf(100)); !strings.Contains(got, "find /") {
		t.Errorf("prompt = %q", strings.SplitN(got, "\n", 2)[0])
	}
	idx := &search.Index{Postings: map[string][]uint32{}}
	s.Update(indexBuiltMsg{index: idx})
	s.Update(keyMsg("esc"))
	if s.Update(keyMsg("/")); s.indexing {
		t.Error("the index was loaded again")
	}
}

// A word only said is found once the index lands; until then the cursor must
// not be taken as seated on the new-chat row, where enter starts a chat.
func TestTheIndexLandingSeatsTheCursor(t *testing.T) {
	s := searchScreen(t)
	idx := s.index
	s.index, s.cursor = nil, 0
	s.Update(keyMsg("/"))
	s.cache.Sessions = s.cache.Sessions[1:2]
	s.filter.SetValue("parser")
	s.applyFilter()
	if n := s.countSessions(); n != 0 {
		t.Fatalf("%d sessions before the index is there", n)
	}
	s.Update(indexBuiltMsg{index: idx})
	if cur, _ := s.selected(); cur.ID != "said" {
		t.Errorf("the cursor is on %q, want the hit", cur.ID)
	}
}

func TestArrowsMoveThroughTheResultsWhileTyping(t *testing.T) {
	s := searchScreen(t)
	s.Update(keyMsg("/"))
	s.filter.SetValue("parser")
	s.applyFilter()
	s.Update(tea.KeyMsg{Type: tea.KeyDown})
	if cur, _ := s.selected(); cur.ID != "tagged" || !s.filtering {
		t.Errorf("↓ went to %q, still typing: %v", cur.ID, s.filtering)
	}
}

func TestAReaderOpensOnTheWordOnlyWhenItWasSaid(t *testing.T) {
	s := searchScreen(t)
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	adapter.Reset([]adapter.Adapter{claudeConvAdapter{}})
	s.filter.SetValue("parser")
	s.applyFilter()
	for id, want := range map[string]string{"said": "parser", "title": ""} {
		for _, sess := range s.cache.Sessions {
			if sess.ID == id {
				s.openReader(sess)
			}
		}
		if s.reader == nil || s.reader.query != want {
			t.Errorf("%s: reader = %+v, want the query %q", id, s.reader, want)
		}
	}
}

type claudeConvAdapter struct{ fakeConvAdapter }

func (claudeConvAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "claude", DisplayName: "Claude", Binary: "claude"}
}

func TestDotNarrowsToTheProjectAndBack(t *testing.T) {
	old := config.CaseInsensitiveFS
	config.CaseInsensitiveFS = true
	t.Cleanup(func() { config.CaseInsensitiveFS = old })
	s := newTestSessions(t)
	s.home, s.workDir = "/Users/test", "/Users/test/Projects/app"
	s.cache.Meta = nil
	s.cache.Sessions = nil
	for id, cwd := range map[string]string{
		"a": "/Users/test/Projects/app", "b": "/Users/test/projects/APP/internal", "c": "/Users/test/Projects/app-two",
		"d": "/Users/test", "e": "",
	} {
		s.cache.Sessions = append(s.cache.Sessions, adapter.Session{CLI: "claude", ID: id, Title: id, Cwd: cwd, LastActiveAt: fixtureTime})
	}
	s.rebuild()
	listed := func() string {
		var ids []string
		for _, r := range sessionRows(s) {
			ids = append(ids, r.session.ID)
		}
		slices.Sort(ids)
		return strings.Join(ids, "")
	}
	seat := func(id string) {
		s.cursor = slices.IndexFunc(s.rows, func(r visibleRow) bool { return r.session.ID == id })
	}
	for _, tc := range []struct{ from, want string }{{"a", "ab"}, {"b", "b"}, {"d", "d"}} {
		seat(tc.from)
		s.Update(keyMsg("."))
		if got := listed(); got != tc.want {
			t.Errorf("from %s: listed %q, want %q", tc.from, got, tc.want)
		}
		if cur, _ := s.selected(); cur.ID != tc.from {
			t.Errorf("from %s: the cursor is on %q", tc.from, cur.ID)
		}
		s.Update(keyMsg("."))
		if got := listed(); got != "abcde" {
			t.Errorf("a second . left %q", got)
		}
	}
	seat("e")
	if s.Update(keyMsg(".")); s.scope != "" || s.note == "" {
		t.Errorf("a session without a project set scope %q, note %q", s.scope, s.note)
	}
	s.cursor = 0
	s.Update(keyMsg("."))
	if got := listed(); got != "ab" || !strings.Contains(s.Status(), "in ~/Projects/app") {
		t.Errorf("from the new-chat row: %q, status %q", got, s.Status())
	}
	if s.Update(keyMsg("esc")); s.scope != "" {
		t.Error("esc did not leave the project")
	}
}

func TestAroundKeepsTheMatchInView(t *testing.T) {
	m := search.Match{Text: strings.Repeat("a", 60) + "HIT" + strings.Repeat("b", 60), Spans: [][2]int{{60, 63}}}
	got := around(m, 30)
	if n := len([]rune(got.Text)); n < 30 || !strings.HasPrefix(got.Text, "…") {
		t.Errorf("cut to %d runes: %q", n, got.Text)
	}
	if sp := got.Spans[0]; string([]rune(got.Text)[sp[0]:sp[1]]) != "HIT" || sp[1] > 30 {
		t.Errorf("span %v of %q", sp, got.Text)
	}
	short := search.Match{Text: "HIT", Spans: [][2]int{{0, 3}}}
	if got := around(short, 30); got.Text != "HIT" || len(got.Spans) != 1 {
		t.Errorf("a short excerpt changed: %+v", got)
	}
}

// Field filters are the same grammar `swrm search` speaks.
func TestSearchAppliesFieldFilters(t *testing.T) {
	s := newTestSessions(t)
	all := s.countSessions()
	if all < 2 {
		t.Fatalf("fixture has %d sessions, need at least 2", all)
	}

	s.filter.SetValue("cli:opencode")
	s.rebuild()

	if n := s.countSessions(); n == 0 || n == all {
		t.Fatalf("cli:opencode matched %d of %d sessions — the filter was ignored", n, all)
	}
	for _, r := range sessionRows(s) {
		if r.session.CLI != "opencode" {
			t.Errorf("cli:opencode let through a %s session", r.session.CLI)
		}
	}
}

// The status line names the filters being applied rather than echoing the raw
// text, so the bar explains itself.
func TestStatusDescribesFiltersRatherThanRawInput(t *testing.T) {
	s := newTestSessions(t)
	s.filter.SetValue("cli:codex fix")
	s.rebuild()

	got := s.Status()
	if !strings.Contains(got, "codex") || !strings.Contains(got, "fix") {
		t.Errorf("status = %q, want it to name both the cli filter and the term", got)
	}
}

func TestStatusCountsOneSessionInTheSingular(t *testing.T) {
	s := newTestSessions(t)
	s.cache.Sessions = s.cache.Sessions[:1]
	s.rebuild()
	if got := ansi.Strip(s.Status()); !strings.HasPrefix(got, "1 session") || strings.Contains(got, "sessions") {
		t.Errorf("status = %q, want one session in the singular", got)
	}
}

// A bad date must say so rather than silently matching nothing.
func TestBadDateFilterIsReported(t *testing.T) {
	s := newTestSessions(t)
	s.filter.SetValue("after:tuesdayish")
	s.rebuild()
	if s.queryErr == nil {
		t.Fatal("a nonsense date produced no error")
	}
	if got := s.Status(); !strings.Contains(got, "not a date") {
		t.Errorf("status = %q, want it to explain the date format", got)
	}
}

// The empty filter box advertises the keys, because an invisible syntax is an
// unused one.
func TestEmptyFilterHintsTheSyntax(t *testing.T) {
	s := newTestSessions(t)
	s.filtering = true
	s.filter.Focus()
	got := s.View(frameOf(wideWidth))
	for _, want := range []string{"cli:", "project:", "branch:", "after:"} {
		if !strings.Contains(got, want) {
			t.Errorf("filter hint is missing %q", want)
		}
	}
}

// The preview pane has the whole excerpt; the row under the hit only has a line.
func TestContentSearchShowsTheMatchingExcerpt(t *testing.T) {
	s := newTestSessions(t)
	s.index = &search.Index{Postings: map[string][]uint32{}}
	s.filter.SetValue("adapters")
	s.contentHits = map[string]contentHit{
		"opencode/ccc": {score: 3, snippet: search.Match{
			Text:  "rewrote the adapters layer today",
			Spans: [][2]int{{12, 20}},
		}},
	}
	s.rebuild()

	got := ansi.Strip(strings.Join(s.matchBlock(sessionRows(s)[0].session, 60), " "))
	if !strings.Contains(got, "rewrote the adapters layer") {
		t.Errorf("match block does not show why the session matched: %q", got)
	}
	if !strings.Contains(got, "matched") {
		t.Errorf("match block is unlabelled: %q", got)
	}
}

// Excerpts arriving for a query the user has already typed past must be
// discarded, not painted over the current results.
func TestStaleSnippetsAreDiscarded(t *testing.T) {
	s := newTestSessions(t)
	s.filter.SetValue("current")
	s.contentHits = map[string]contentHit{"opencode/ccc": {score: 1}}

	s.Update(snippetsMsg{
		forQuery: "an older query",
		byKey:    map[string]search.Match{"opencode/ccc": {Text: "stale excerpt"}},
	})
	if got := s.contentHits["opencode/ccc"].snippet.Text; got != "" {
		t.Errorf("adopted a stale excerpt: %q", got)
	}

	s.Update(snippetsMsg{
		forQuery: "current",
		byKey:    map[string]search.Match{"opencode/ccc": {Text: "fresh excerpt"}},
	})
	if got := s.contentHits["opencode/ccc"].snippet.Text; got != "fresh excerpt" {
		t.Errorf("excerpt for the current query = %q, want it adopted", got)
	}
}

func TestAContentHitOpensTheReaderOnTheWordTheIndexMatched(t *testing.T) {
	s := searchScreen(t)
	s.query, _ = search.ParseQuery("na parser")
	if got := readerTerm(s.query); got != "parser" {
		t.Errorf("reader term = %q, want the longest indexed word", got)
	}
}

func TestEnterOnAContentHitOpensTheReader(t *testing.T) {
	s := searchScreen(t)
	s.width, s.height = wideWidth, 30
	s.filter.SetValue("parser")
	s.applyFilter()
	for i, r := range s.rows {
		if r.inside && !r.isHeader {
			s.cursor = i
		}
	}
	if cur, _ := s.selected(); cur.ID != "said" {
		t.Fatalf("cursor on %q", cur.ID)
	}
	s.Update(keyMsg("enter"))
	if s.reader == nil || s.resuming {
		t.Fatalf("enter on a content hit: reader %v, resuming %v", s.reader != nil, s.resuming)
	}
}

func scanOf(cli, id string) scanResultMsg {
	return scanResultMsg{result: session.ScanResult{CLIID: cli, Sessions: []adapter.Session{
		{CLI: cli, ID: id, Title: id, LastActiveAt: time.Now()},
	}}}
}

func TestScanUnderABuiltIndexMarksItStale(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.index = &search.Index{}
	s.scanning = 2
	s.Update(scanOf("claude", "1"))
	if !s.indexStale {
		t.Fatal("a merged scan under a built index did not mark it stale")
	}
	s.Update(scanOf("codex", "2"))
	if !s.indexing {
		t.Error("the index was not rebuilt once the scan settled")
	}
}

func TestRescanDuringIndexBuildRebuildsWhenTheBuildLands(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.indexing = true
	s.Update(keyMsg("r"))
	s.scanning = 1
	s.Update(scanOf("claude", "1"))
	if !s.indexStale {
		t.Fatal("the scan settling during an index build cleared indexStale")
	}
	_, cmd := s.Update(indexBuiltMsg{index: &search.Index{}})
	if !s.indexing || s.indexStale || cmd == nil {
		t.Errorf("a stale build did not start a rebuild: indexing=%v stale=%v", s.indexing, s.indexStale)
	}
}

func TestStaleBuildWaitsForARunningScan(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.indexing, s.indexStale, s.scanning = true, true, 1
	s.Update(indexBuiltMsg{index: &search.Index{}})
	if s.indexing || !s.indexStale {
		t.Errorf("rebuilt under a running scan: indexing=%v stale=%v", s.indexing, s.indexStale)
	}
}

// A query with no hits leaves only the new-chat row; taking the typo back must
// not leave the cursor there, where enter starts a chat.
func TestATypoTakenBackSeatsTheCursorOnTheHit(t *testing.T) {
	s := searchScreen(t)
	typeFilter(s, "parserx")
	if n := s.countSessions(); n != 0 {
		t.Fatalf("the typo still matches %d sessions", n)
	}
	s.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if cur, _ := s.selected(); cur.ID != "title" {
		t.Errorf("the cursor is on %q, want the top hit", cur.ID)
	}
}

// Narrowing a search to a project lists hits whose excerpts were never read.
func TestDotMidSearchReadsExcerptsForTheHitsItLeaves(t *testing.T) {
	s := newTestSessions(t)
	s.cache.Meta, s.cache.Sessions = map[string]*session.SessionMeta{}, nil
	s.index = &search.Index{Postings: map[string][]uint32{}}
	for i := range excerptsShown + 5 {
		cwd := "/w/a"
		if i >= excerptsShown {
			cwd = "/w/b"
		}
		id, at := fmt.Sprintf("s%02d", i), fixtureTime.Add(-time.Duration(i)*time.Minute)
		s.cache.Sessions = append(s.cache.Sessions, adapter.Session{CLI: "claude", ID: id, Title: "t", Cwd: cwd, LastActiveAt: at})
		s.index.Docs = append(s.index.Docs, search.Doc{CLI: "claude", SessionID: id, Cwd: cwd, LastActiveAt: at})
		s.index.Postings["parser"] = append(s.index.Postings["parser"], uint32(i))
	}
	s.filter.SetValue("parser")
	s.applyFilter()
	s.Update(snippetsMsg{seq: s.snippetSeq, forQuery: "parser"})
	s.cursor = lastSessionRow(s)
	if got := rowsOf(s); strings.Contains(got, "\n  ") {
		t.Fatalf("excerpts nobody read are shown:\n%s", got)
	}

	var tick snippetTickMsg
	for _, m := range collectMsgs(s.toggleScope()) {
		if m, ok := m.(snippetTickMsg); ok {
			tick = m
		}
	}
	if tick.seq != s.snippetSeq || len(tick.results) == 0 || tick.results[0].Doc.Cwd != "/w/b" {
		t.Errorf("no read was scheduled for the project's hits: %+v", tick)
	}
	if n := strings.Count(rowsOf(s), "\n  "); n != 5 {
		t.Errorf("%d excerpt rows for 5 hits:\n%s", n, rowsOf(s))
	}
}

func TestCursorKeysInTheSearchBoxKeepTheExcerpts(t *testing.T) {
	s := searchScreen(t)
	typeFilter(s, "parser")
	s.Update(snippetsMsg{seq: s.snippetSeq, forQuery: "parser", byKey: map[string]search.Match{
		"claude/said": {Text: "the parser drops it", Spans: [][2]int{{4, 10}}}}})
	before := rowsOf(s)
	s.Update(keyMsg("left"))
	s.Update(tea.KeyMsg{Type: tea.KeyHome})
	if got := rowsOf(s); got != before {
		t.Errorf("moving in the search box changed the list:\n%s\nwant\n%s", got, before)
	}
}

func TestAClickWorksWhileTheSearchBoxHasFocus(t *testing.T) {
	registerFakeAdapter()
	s := newTestSessions(t)
	s.width, s.height = wideWidth, testHeight
	s.cursor = firstSessionRow(s)
	s.filtering = true
	if s.click(wideWidth-5, 4); s.reader == nil {
		t.Error("a click on the conversation did nothing while the search box had focus")
	}
}

func firstSessionRow(s *sessionsScreen) int {
	for i, r := range s.rows {
		if !r.isHeader && !r.isNewChat {
			return i
		}
	}
	return -1
}

func lastSessionRow(s *sessionsScreen) int {
	for i := len(s.rows) - 1; i >= 0; i-- {
		if !s.rows[i].isHeader && !s.rows[i].isNewChat {
			return i
		}
	}
	return -1
}

func typeFilter(s *sessionsScreen, text string) {
	s.filtering = true
	s.filter.Focus()
	for _, r := range text {
		s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func TestFilterSeatsCursorOnTopHit(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = 0
	typeFilter(s, "e")
	if s.cursor != firstSessionRow(s) {
		t.Fatalf("cursor = %d, want first session row %d", s.cursor, firstSessionRow(s))
	}
	// A selected session that stays in the matches must not keep the cursor off the top hit.
	s.cursor = lastSessionRow(s)
	typeFilter(s, "s")
	if s.cursor != firstSessionRow(s) {
		t.Fatalf("cursor = %d after another keystroke, want %d", s.cursor, firstSessionRow(s))
	}
	if _, ok := s.selected(); !ok {
		t.Fatal("enter after filtering would start a new chat")
	}
}

func TestFilterEscAndRescanKeepFollowingTheSession(t *testing.T) {
	s := newTestSessions(t)
	typeFilter(s, "e")
	s.cursor = lastSessionRow(s)
	want, _ := s.selected()
	s.rebuild()
	if got, _ := s.selected(); session.Key(got) != session.Key(want) {
		t.Fatalf("a rebuild moved the selection from %s to %s", session.Key(want), session.Key(got))
	}
	s.Update(keyMsg("esc"))
	if got, _ := s.selected(); session.Key(got) != session.Key(want) {
		t.Fatalf("clearing the filter moved the selection from %s to %s", session.Key(want), session.Key(got))
	}
}

func TestContentSearchResultsSeatCursorOnTopHit(t *testing.T) {
	s := newTestSessions(t)
	s.index = &search.Index{
		Docs:     []search.Doc{{CLI: "opencode", SessionID: "ccc"}, {CLI: "claude", SessionID: "aaa"}},
		Postings: map[string][]uint32{"adapters": {0, 1}},
	}
	s.filter.SetValue("adapters")
	s.cursor = lastSessionRow(s)
	s.applyFilter()
	if s.cursor != firstSessionRow(s) {
		t.Fatalf("cursor = %d, want first session row %d", s.cursor, firstSessionRow(s))
	}
}

// The . scope folds case only where the file system does (config.PathKey),
// and home is only itself whatever its case.
func TestScopeFollowsThePlatformCaseRule(t *testing.T) {
	old := config.CaseInsensitiveFS
	t.Cleanup(func() { config.CaseInsensitiveFS = old })
	s := &sessionsScreen{home: "/Users/test"}
	in := func(scope, cwd string) bool {
		s.scope = scope
		return s.inScope(adapter.Session{Cwd: cwd})
	}

	config.CaseInsensitiveFS = false
	if in("/src/Proj", "/src/proj") || in("/src/Proj", "/src/proj/sub") {
		t.Error("a case-sensitive file system folded /src/proj into /src/Proj")
	}
	if !in("/src/Proj", "/src/Proj/sub") {
		t.Error("a folder below the scope is out of it")
	}

	config.CaseInsensitiveFS = true
	if !in("/src/Proj", "/src/proj/sub") {
		t.Error("a case-insensitive file system kept /src/proj/sub out of /src/Proj")
	}
	if in("/Users/Test", "/Users/test/elsewhere") {
		t.Error("home spelled in another case took in everything below it")
	}
	if !in("/Users/Test", "/users/test") {
		t.Error("home itself is out of its own scope")
	}
}

func TestIndexBuildIsNotStartedTwice(t *testing.T) {
	s := newTestSessions(t)
	s.indexing = true
	for _, m := range collectMsgs(s.startFilter()) {
		if _, built := m.(indexBuiltMsg); built {
			t.Error("opening the search started a second index build")
		}
	}
}

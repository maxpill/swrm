// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
)

// agentMessages is a session shaped like real ones: a long prompt, a turn with
// a long tool run, and a short second exchange.
func agentMessages() []adapter.Message {
	at := time.Date(2026, 12, 18, 14, 2, 0, 0, time.Local)
	prompt := make([]string, 20)
	for i := range prompt {
		prompt[i] = fmt.Sprintf("requirement %02d", i+1)
	}
	prompt[18] = "requirement 19 mentions the walrus"
	calls := make([]adapter.ToolCall, 9)
	for i := range calls {
		calls[i] = adapter.ToolCall{Name: "Bash", Summary: fmt.Sprintf("go test ./pkg%d", i+1), Output: fmt.Sprintf("ok pkg%d", i+1)}
	}
	calls[4] = adapter.ToolCall{Name: "Read", Summary: "/Users/test/proj/internal/giraffe.go"}
	calls[0].Command = "go test ./pkg1 \\\n  -run Walnut"
	edit := adapter.ToolCall{Name: "Edit", Summary: "/Users/test/proj/lexer.go", Files: []string{"/Users/test/proj/lexer.go"},
		Output: "The file has been updated"}
	calls[6], calls[7] = edit, edit
	calls[6].SetDiff(" func Lex() {\n-\tfor i := 0; i < len(s); i++ {\n+\tfor _, r := range s {")
	calls[7].SetDiff("+// Lex reads runes.")
	calls[8].Label, calls[8].Failed = "Run the parser tests", true
	return []adapter.Message{
		{Speaker: "You", Text: strings.Join(prompt, "\n"), At: at, Anchor: "u1"},
		{Speaker: "Claude", Text: "Reading the code first.", At: at.Add(time.Minute), Anchor: "a1", Tools: calls},
		{Speaker: "Claude", Text: "Halfway: the parser is fixed.", At: at.Add(5 * time.Minute), Anchor: "a2"},
		{Speaker: "Claude", Text: "Done. All tests pass.", At: at.Add(7 * time.Minute), Anchor: "a3"},
		{Speaker: "You", Text: "commit it", At: at.Add(30 * time.Minute), Anchor: "u2"},
		{Speaker: "Claude", Text: "Committed.", At: at.Add(31 * time.Minute), Anchor: "a4",
			Tools: []adapter.ToolCall{{Name: "Bash", Summary: "git commit"}}},
	}
}

func openAgentReader(t *testing.T, width, height int) *sessionsScreen {
	t.Helper()
	s := openTestReader(t, nil)
	s.width, s.height = width, height
	sess := adapter.Session{CLI: "claude", ID: "abc", Title: "parser", Cwd: "/Users/test/proj"}
	s.reader = newReader(s.t, sess, "/Users/test", &s.readerPrefs, width, height-chromeHeight)
	s.Update(s.reader.loaded(agentMessages(), nil)())
	return s
}

// keysTo sends keys and runs the command each returns, so renders land.
func keysTo(s *sessionsScreen, keys ...string) {
	for _, k := range keys {
		if _, cmd := s.Update(keyMsg(k)); cmd != nil {
			if msg := cmd(); msg != nil {
				s.Update(msg)
			}
		}
	}
}

// typeFind types a query without running the commands that blink its cursor.
func typeFind(s *sessionsScreen, query string) {
	for _, ch := range "/" + query {
		s.Update(keyMsg(string(ch)))
	}
}

// numbered is n lines, each with its number.
func numbered(n int, format string) string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(format, i)
	}
	return strings.Join(out, "\n")
}

func document(r *reader) string { return ansi.Strip(strings.Join(r.doc.lines, "\n")) }

func TestFlowHangsItemsAndKeepsFlagsWhole(t *testing.T) {
	for name, tc := range map[string]struct {
		in    string
		width int
		want  string
	}{
		"bullet":       {"• one two three four", 12, "• one two\n  three four"},
		"nested":       {"  • one two three four", 14, "  • one two\n    three four"},
		"number":       {"10. one two three", 12, "10. one two\n    three"},
		"flag":         {"run it with --dry-run now", 14, "run it with\n--dry-run now"},
		"full stop":    {"see internal/tui.", 17, "see internal/tui."},
		"quote":        {"│ one two three four", 12, "│ one two\n│ three four"},
		"long word":    {strings.Repeat("x", 25), 10, strings.Repeat("x", 10) + "\n" + strings.Repeat("x", 10) + "\nxxxxx"},
		"wide runes":   {"漢字漢字漢字漢字", 10, "漢字漢字漢\n字漢字"},
		"code indent":  {"    return foo(bar, baz)", 18, "    return\n    foo(bar, baz)"},
		"blank lines":  {"a\n\nb", 10, "a\n\nb"},
		"one grapheme": {"- " + strings.Repeat("\u0903", 20), 10, "- " + strings.Repeat("\u0903", 8) + "\n  " + strings.Repeat("\u0903", 8) + "\n  " + strings.Repeat("\u0903", 4)},
		"hang too big": {strings.Repeat(" ", 12) + "one two three", 16, strings.Repeat(" ", 12) + "one\ntwo three"},
	} {
		if got := flow(tc.in, tc.width); got != tc.want {
			t.Errorf("%s: flow = %q, want %q", name, got, tc.want)
		}
	}
}

// Lines are drawn beside the rail and the scrollbar, so a colour left open at a
// line end would reach them.
func TestFlowClosesStylesOnEveryLine(t *testing.T) {
	in := "\x1b[1mbold words that wrap\nand run on\x1b[0m then \x1b[32mgreen ones too\x1b[0m"
	out := flow(in, 12)
	if got, want := strings.Join(strings.Fields(ansi.Strip(out)), " "), "bold words that wrap and run on then green ones too"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	for _, l := range strings.Split(out, "\n") {
		cells, open := styledCells(l, "")
		if open != "" {
			t.Errorf("line %q leaves %q open", l, open)
		}
		if strings.HasPrefix(ansi.Strip(l), "and run on") && cells[0].style != "\x1b[1m" {
			t.Errorf("a bold run lost its weight on the next line: %q", l)
		}
	}
}

// A minified file or a data URL is one line.
func TestALongLineLaysOutInLinearMemory(t *testing.T) {
	th := NewTheme()
	alloc := func(n int) uint64 {
		msgs := []adapter.Message{{Speaker: "Claude", Text: "- " + strings.Repeat("x", n), Anchor: "a"}}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		renderTranscript(th, msgs, transcriptOpts{cli: "claude", width: 120}, nil)
		runtime.ReadMemStats(&after)
		return (after.TotalAlloc - before.TotalAlloc) >> 10
	}
	if half, whole := alloc(100<<10), alloc(200<<10); whole > 3*half || whole > 200<<10 {
		t.Errorf("a line of 100 KB allocates %d KB, one of 200 KB %d KB", half, whole)
	}
}

func FuzzFlow(f *testing.F) {
	f.Add("• one \x1b[1mtwo\x1b[0m three", 10)
	f.Add("│ quote │ │ deep\n\t\ttabs", 20)
	f.Add("  12) 漢字 👩‍👩‍👧 e\u0301", 11)
	f.Add("│ - "+strings.Repeat("\u0903", 120)+" x", 12)
	f.Fuzz(func(t *testing.T, s string, width int) {
		if width < 10 || width > 200 || len(s) > 4<<10 {
			t.Skip()
		}
		s = adapter.StripControls(strings.ToValidUTF8(s, "\uFFFD"))
		letters := func(s string) string {
			return strings.Map(func(r rune) rune {
				if r == ' ' || r == '\n' || r == '│' {
					return -1
				}
				return r
			}, s)
		}
		out := flow(s, width)
		for _, l := range strings.Split(out, "\n") {
			if w := ansi.StringWidth(l); w > width {
				t.Errorf("line %q is %d wide, want at most %d", l, w, width)
			}
		}
		if got, want := letters(out), letters(expandTabs(s)); got != want {
			t.Errorf("flow lost text: %q, want %q", got, want)
		}
	})
}

func TestReaderDetailLevels(t *testing.T) {
	th := NewTheme()
	normal, _ := layOut(th, agentMessages(), 80, true, detailNormal)
	full, _ := layOut(th, agentMessages(), 80, true, detailFull)
	brief, _ := layOut(th, agentMessages(), 80, true, detailBrief)
	for _, tc := range []struct {
		name, doc string
		has, not  []string
	}{
		{"normal", ansi.Strip(normal),
			[]string{"requirement 08", "… 12 more lines · space", "run     go test ./pkg1", "run     go test ./pkg6", "read    /Users/test/proj/internal/giraffe.go",
				"edit    /Users/test/proj/lexer.go", "+     for _, r := range s {", "+ // Lex reads runes.", "run     Run the parser tests", "$ go test ./pkg9", "● Halfway"},
			[]string{"requirement 09", "ok pkg1", "has been updated", "step"}},
		{"full", ansi.Strip(full),
			[]string{"requirement 20", "run     go test ./pkg6", "ok pkg6", "+     for _, r := range s {", "run     Run the parser tests", "$ go test ./pkg9", "● Halfway"},
			[]string{"more line", "has been updated", "step"}},
		{"brief", ansi.Strip(brief),
			[]string{"requirement 08", "… 2 messages · 9 calls · +2 −1 · space", "● Done. All tests pass.", "commit it", "● Committed."},
			[]string{"Halfway", "Reading the code", "go test", "step"}},
	} {
		for _, want := range tc.has {
			if !strings.Contains(tc.doc, want) {
				t.Errorf("%s is missing %q:\n%s", tc.name, want, tc.doc)
			}
		}
		for _, no := range tc.not {
			if strings.Contains(tc.doc, no) {
				t.Errorf("%s still shows %q:\n%s", tc.name, no, tc.doc)
			}
		}
	}
}

func TestReaderSpaceOpensAndFoldsTheCursorMessage(t *testing.T) {
	s := openAgentReader(t, wideWidth, 30)
	r := s.reader
	keysTo(s, "g", " ")
	if doc := document(r); !strings.Contains(doc, "requirement 20") || strings.Contains(doc, "ok pkg3") {
		t.Fatalf("space on the prompt should open it and nothing else:\n%s", doc)
	}
	keysTo(s, " ")
	if doc := document(r); strings.Contains(doc, "requirement 20") {
		t.Fatalf("a second space should fold it:\n%s", doc)
	}
	keysTo(s, "]", " ")
	if doc := document(r); !strings.Contains(doc, "go test ./pkg3") || !strings.Contains(doc, "ok pkg3") {
		t.Fatalf("space on a turn should list every call with its output:\n%s", doc)
	}
}

func TestReaderSpaceInBriefOpensTheExchange(t *testing.T) {
	s := openAgentReader(t, wideWidth, 30)
	keysTo(s, "g", "t", "t", " ")
	doc := document(s.reader)
	if !strings.Contains(doc, "Halfway") || !strings.Contains(doc, "Run the parser tests") {
		t.Fatalf("space in brief should show the whole exchange:\n%s", doc)
	}
	if strings.Contains(doc, "git commit") {
		t.Errorf("the other exchange opened too:\n%s", doc)
	}
}

// Opening a session from a content search lands on the term, so a match inside
// something folded has to unfold it.
func TestReaderFindRevealsWhatIsFolded(t *testing.T) {
	for _, tc := range []struct {
		query string
		keys  []string
	}{
		{"walrus", nil},
		{"walnut", nil},
		{"halfway", []string{"t", "t"}},
		{"giraffe", []string{"t", "t"}},
	} {
		s := openAgentReader(t, wideWidth, 30)
		r := s.reader
		keysTo(s, tc.keys...)
		if strings.Contains(strings.ToLower(document(r)), tc.query) {
			t.Fatalf("%q is already visible in %s", tc.query, r.detail)
		}
		keysTo(s, "/")
		for _, ch := range tc.query {
			s.Update(keyMsg(string(ch)))
		}
		keysTo(s, "enter")
		if len(r.matches) == 0 || !strings.Contains(strings.ToLower(shown(r)), tc.query) {
			t.Errorf("%s: %q was not revealed:\n%s", r.detail, tc.query, shown(r))
		}
	}
}

// What a call changed, returned or failed with is folded too.
func TestFindOpensWhatACallHolds(t *testing.T) {
	diff := func(c adapter.ToolCall) adapter.ToolCall {
		return withDiff(c, numbered(60, "+row %d")+"\n+zebra here")
	}
	long := numbered(60, "line %d")
	files := edited("/p/a.go", 1, 0)
	files.Files = strings.Fields(strings.Repeat("/p/some/directory/file.go ", 8) + "/p/zebra.go")
	for name, c := range map[string]adapter.ToolCall{
		"diff":                {Name: "Edit", Files: []string{"/p/a.go"}},
		"output":              {Name: "Bash", Summary: "cat a", Output: long + "\nzebra here\n" + long},
		"output under a diff": {Name: "Edit", Files: []string{"/p/a.go"}, Diff: "+row", Output: "zebra updated"},
		"error":               {Name: "Bash", Summary: "cat a", Failed: true, Error: "zebra not found\n" + long},
		"command":             {Name: "Bash", Summary: "cat a", Label: "Look", Command: "cat a |\n  grep zebra"},
		"label":               {Name: "Bash", Summary: "cat a", Label: strings.Repeat("look around ", 12) + "zebra"},
		"files":               files,
		"plan":                {Name: "ExitPlanMode", Plan: strings.Repeat("- step\n", 40) + "- **zebra** here"},
		"dismissed question":  {Name: "AskUserQuestion", Questions: []adapter.Question{{Text: "Which?"}}, Failed: true, Error: "zebra said no"},
	} {
		if name == "diff" {
			c = diff(c)
		}
		for d := range detail(3) {
			s := openTestReader(t, []adapter.Message{
				{Speaker: "You", Text: "go", Anchor: "u"}, {Speaker: "Claude", Text: "Looking.", Anchor: "a", Tools: []adapter.ToolCall{c}},
				{Speaker: "Claude", Text: "Done.", Anchor: "b"},
			})
			r := s.reader
			r.detail = d
			s.Update(r.renderCmd()())
			typeFind(s, "zebra")
			keysTo(s, "enter")
			if len(r.matches) == 0 || !strings.Contains(shown(r), "zebra") {
				t.Errorf("%s in %s: %d matches, on screen:\n%s", name, d, len(r.matches), shown(r))
			}
		}
	}
}

// An edit's "file updated" stays out of the way of a search for the file.
func TestFindShowsAnEchoOnlyForItsOwnWords(t *testing.T) {
	c := withDiff(edited("/p/lexer.go", 0, 0), "+row")
	c.Output = "The file lexer.go has been updated"
	for query, want := range map[string]bool{"lexer": false, "updated": true} {
		if got := logOf(t, 80, transcriptOpts{cwd: "/p", reveal: query}, c); strings.Contains(got, "has been updated") != want {
			t.Errorf("%q shows the output: %v\n%s", query, !want, got)
		}
	}
}

// A phrase is found wherever its block happens to wrap.
func TestFindSeesPhrasesAcrossTheWrap(t *testing.T) {
	long := strings.ReplaceAll(numbered(40, "w%d"), "\n", " ")
	for name, text := range map[string]string{
		"paragraph": long, "quote": "> " + long, "nested quote": "> > " + long, "list": "- " + long, "quote in a list": "- a\n\n  > " + long,
		"code": "```\n" + long + "\n```",
	} {
		doc := renderTranscript(NewTheme(), []adapter.Message{{Speaker: "Claude", Text: text, Anchor: "a"}}, transcriptOpts{cli: "claude", width: 60}, nil)
		r := &reader{doc: doc}
		for i := range 39 {
			r.query = fmt.Sprintf("w%d w%d", i, i+1)
			if r.applyQuery(); len(r.matches) == 0 {
				t.Errorf("%s: %q is not found", name, r.query)
			}
		}
	}
}

func TestReaderFindIsLiveAndEscRestoresThePlace(t *testing.T) {
	s := openTestReader(t, longReaderMessages())
	r := s.reader
	r.msgs[25].Text = "needle here"
	r.renderedFor = 0
	s.Update(r.renderCmd()())
	s.Update(keyMsg("g"))
	s.Update(keyMsg("}"))
	offset, cursor := r.vp.YOffset, r.cursorMsg
	keysTo(s, "/")
	for _, ch := range "needle" {
		s.Update(keyMsg(string(ch)))
	}
	if !strings.Contains(shown(r), "needle here") || r.cursorMsg != 25 {
		t.Fatalf("typing did not move to the match: cursor %d\n%s", r.cursorMsg, shown(r))
	}
	keysTo(s, "esc")
	if r.vp.YOffset != offset || r.cursorMsg != cursor || r.query != "" {
		t.Errorf("esc left offset %d cursor %d query %q, want %d %d and none", r.vp.YOffset, r.cursorMsg, r.query, offset, cursor)
	}
}

func TestReaderReloadKeepsThePlaceByAnchor(t *testing.T) {
	s := openTestReader(t, longReaderMessages())
	r := s.reader
	s.Update(keyMsg("g"))
	for range 5 {
		s.Update(keyMsg("]"))
	}
	row := r.doc.msgLine[r.cursorMsg] - r.vp.YOffset
	// The reload drops an abandoned prompt above the cursor and adds a turn.
	fresh := slices.Delete(slices.Clone(r.msgs), 2, 3)
	fresh = append(fresh, adapter.Message{Speaker: "Claude", Text: "new turn", Anchor: "new"})
	s.Update(r.loaded(fresh, nil)())
	if got := r.msgs[r.cursorMsg].Anchor; got != "f" {
		t.Errorf("the cursor moved to %q, want f", got)
	}
	if got := r.doc.msgLine[r.cursorMsg] - r.vp.YOffset; got != row {
		t.Errorf("the message moved from screen row %d to %d", row, got)
	}

	s.Update(keyMsg("G"))
	fresh = append(slices.Clone(r.msgs), adapter.Message{Speaker: "Claude", Text: "the newest", Anchor: "newest"})
	s.Update(r.loaded(fresh, nil)())
	if !strings.Contains(shown(r), "the newest") || r.cursorMsg != len(r.msgs)-1 {
		t.Errorf("a reload at the bottom did not follow the new turn:\n%s", shown(r))
	}
}

func TestReaderReloadFailureKeepsTheTranscript(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.loaded(nil, fmt.Errorf("locked"))
	if s.reader.err != nil || !strings.Contains(s.reader.note, "locked") || !strings.Contains(shown(s.reader), "fix it then") {
		t.Errorf("err %v, note %q, shown:\n%s", s.reader.err, s.reader.note, shown(s.reader))
	}
}

func TestReaderStepsThroughSessions(t *testing.T) {
	s := previewScreen(t)
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	adapter.Register(fakeConvAdapter{})
	for i := range s.cache.Sessions {
		s.cache.Sessions[i].CLI = "fakeconv"
	}
	s.rebuild()
	s.cursor = firstSessionRow(s)
	keysTo(s, "v")
	if s.reader == nil || s.reader.sess.ID != "one" {
		t.Fatalf("reader = %+v, want session one", s.reader)
	}
	keysTo(s, "J")
	if s.reader.sess.ID != "two" {
		t.Fatalf("J opened %q, want two", s.reader.sess.ID)
	}
	keysTo(s, "J")
	if s.reader.sess.ID != "two" || s.reader.note == "" {
		t.Errorf("J past the end should stay and say so: %q, note %q", s.reader.sess.ID, s.reader.note)
	}
	keysTo(s, "K")
	if s.reader.sess.ID != "one" {
		t.Errorf("K opened %q, want one", s.reader.sess.ID)
	}
	keysTo(s, "esc")
	if cur, _ := s.selected(); cur.ID != "one" {
		t.Errorf("the list cursor is on %q, want the session last read", cur.ID)
	}
}

func TestReaderRail(t *testing.T) {
	s := openAgentReader(t, 160, 20)
	r := s.reader
	if r.railWidth() == 0 {
		t.Fatal("no rail at 160 columns with two prompts")
	}
	rail := ansi.Strip(strings.Join(r.railLines()[:2], "\n"))
	if !strings.Contains(rail, "Dec 18 requirement 01") || !strings.Contains(rail, "14:32  commit it") {
		t.Errorf("rail:\n%s", rail)
	}

	r.click(3, 0)
	if r.cursorMsg != 0 || r.vp.YOffset != 0 {
		t.Errorf("a click on the first prompt left cursor %d offset %d", r.cursorMsg, r.vp.YOffset)
	}
	r.click(3, 1)
	if r.msgs[r.cursorMsg].Anchor != "u2" {
		t.Errorf("a click on the second prompt went to %q", r.msgs[r.cursorMsg].Anchor)
	}
	r.click(3, 9)
	if r.msgs[r.cursorMsg].Anchor != "u2" {
		t.Error("a click below the prompts moved the cursor")
	}
	s.Update(keyMsg("g"))
	r.click(r.railCols()+6, r.doc.msgLine[1]+1-r.vp.YOffset)
	if r.msgs[r.cursorMsg].Anchor != "a1" {
		t.Errorf("a click on a turn went to %q", r.msgs[r.cursorMsg].Anchor)
	}

	keysTo(s, "b")
	if r.railWidth() != 0 {
		t.Error("b left the rail on")
	}
	if narrow := openAgentReader(t, wideWidth-1, 20); narrow.reader.railWidth() != 0 {
		t.Error("the rail took space on a narrow terminal")
	}
}

func TestReaderStickyPromptNamesTheExchangeOnScreen(t *testing.T) {
	s := openAgentReader(t, wideWidth, 14)
	r := s.reader
	s.Update(keyMsg("g"))
	if l := ansi.Strip(r.subline(r.t, wideWidth)); strings.TrimSpace(l) != "" {
		t.Errorf("the prompt is on screen and repeated above it: %q", l)
	}
	for range 14 {
		s.Update(keyMsg("j"))
	}
	if l := ansi.Strip(r.subline(r.t, wideWidth)); !strings.Contains(l, "❯ requirement 01") {
		t.Errorf("sticky prompt = %q, want the first exchange", l)
	}
}

func TestReaderPathsAreRelative(t *testing.T) {
	const cwd, home = "/Users/test/proj", "/Users/test"
	for in, want := range map[string]string{
		"/Users/test/proj/internal/a.go":         "internal/a.go",
		"/Users/test/other/a.go":                 "~/other/a.go",
		"cd /Users/test/proj && go test ./...":   "go test ./...",
		"/Users/tester/a.go":                     "/Users/tester/a.go",
		"rg foo /Users/test/proj /etc/hosts":     "rg foo ~/proj /etc/hosts",
		"cat /Users/test/project-two/readme.txt": "cat ~/project-two/readme.txt",
		"cat /private/Users/test/proj/a.go":      "cat /private/Users/test/proj/a.go",
		"$ROOT/Users/test/proj/a ./Users/test/b": "$ROOT/Users/test/proj/a ./Users/test/b",
		"-f=/Users/test/proj/a '/Users/test/b'":  "-f=a '~/b'",
		"/Users/test/proj/a:/Users/test/proj/b":  "a:b",
	} {
		if got := shortPaths(in, cwd, home); got != want {
			t.Errorf("shortPaths(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every line the screens draw has to fit, or the terminal wraps it and the
// frame loses a row.
func TestScreensFitTheirWidth(t *testing.T) {
	msgs := agentMessages()
	msgs[1].Text = "| a | b |\n|---|---|\n| " + strings.Repeat("wide cell ", 30) + " | x |\n\n" +
		strings.Repeat("unbroken", 40) + "\n\n- " + strings.Repeat("item words ", 40) + "\n\n```go\n" + strings.Repeat("code(); ", 40) + "\n```"
	msgs[4].Text = "# 漢字 " + strings.Repeat("漢字", 80)
	wide := strings.Repeat("漢字 ", 60)
	msgs[3].Tools = append(msgs[3].Tools,
		adapter.ToolCall{Name: "Edit", Files: []string{"/w/" + strings.Repeat("long", 60) + ".go"}, Diff: "@@ -1 +1 @@\n-" + wide + "\n+" + wide, Added: 1, Removed: 1},
		adapter.ToolCall{Name: "Bash", Label: wide, Summary: wide, Output: wide, Failed: true, Error: wide})
	for _, width := range []int{80, 100, 120, 178, 200} {
		for _, raw := range []bool{false, true} {
			for d := range detail(3) {
				s := openTestReader(t, nil)
				s.width, s.height = width, 40
				s.readerPrefs = readerPrefs{raw: raw, detail: d}
				sess := adapter.Session{CLI: "claude", ID: "abc", Title: strings.Repeat("title ", 50), Cwd: "/Users/test/proj"}
				s.reader = newReader(s.t, sess, "/Users/test", &s.readerPrefs, width, 40-chromeHeight)
				s.Update(s.reader.loaded(msgs, nil)())
				for ; ; s.Update(keyMsg("pgdown")) {
					for _, l := range strings.Split(readerFrame(s, Frame{Width: width, Height: 40 - chromeHeight, T: s.t}), "\n") {
						if w := ansi.StringWidth(l); w > width {
							t.Fatalf("reader at %d (raw %v, %s): %d wide: %q", width, raw, d, w, ansi.Strip(l))
						}
					}
					if s.reader.vp.AtBottom() {
						break
					}
				}
			}
		}
		s := newTestSessions(t)
		s.width, s.height, s.cursor = width, testHeight, firstSessionRow(s)
		showMessages(s, msgs)
		s.Update(costsMsg{costs: map[string]float64{"claude/aaa": 12.34, "claude/ddd": 1849.13}})
		for _, query := range []string{"", "word"} {
			if query != "" {
				s.index = &search.Index{Postings: map[string][]uint32{}}
				s.filter.SetValue(query)
				s.contentHits = map[string]contentHit{"opencode/ccc": {score: 1, snippet: search.Match{
					Text: strings.Repeat("漢字 ", 60) + "word " + strings.Repeat("after ", 40), Spans: [][2]int{{180, 184}},
				}}}
				s.rebuild()
			}
			for s.peek(-1000); ; s.peek(3) {
				top := s.paneTop
				for _, l := range strings.Split(s.View(frameOf(width)), "\n") {
					if w := ansi.StringWidth(l); w > width {
						t.Fatalf("list at %d, query %q: %d wide: %q", width, query, w, ansi.Strip(l))
					}
				}
				if s.peek(1); s.paneTop == top {
					break
				}
			}
		}
	}
}

func TestAPromptWithoutAReplyShowsItsReasonAndFindSeesIt(t *testing.T) {
	msgs := []adapter.Message{{Speaker: "You", Text: "do it", Anchor: "u", Note: "the run ended with an error " + strings.Repeat("and more ", 12) + "LAST"}}
	doc := renderTranscript(NewTheme(), msgs, transcriptOpts{cli: "claude", width: 80, raw: true}, nil)
	if !strings.Contains(document(&reader{doc: doc}), "LAST") {
		t.Error("a long reason is cut")
	}
	if !strings.Contains(document(&reader{doc: doc}), "the run ended with an error") {
		t.Fatalf("no reason on the page:\n%s", ansi.Strip(strings.Join(doc.lines, "\n")))
	}
	if !slices.ContainsFunc(doc.plain, func(l string) bool { return strings.Contains(l, "ended with an error") }) {
		t.Error("find cannot see the reason")
	}
}

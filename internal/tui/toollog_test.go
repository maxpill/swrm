// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
)

func edited(file string, added, removed int) adapter.ToolCall {
	return adapter.ToolCall{Name: "Edit", Files: []string{file}, Added: added, Removed: removed}
}

func ran(label string, failed bool) adapter.ToolCall {
	return adapter.ToolCall{Name: "Bash", Summary: "make " + label, Label: label, Failed: failed}
}

// logOf is what a turn's calls look like at a detail level, less the gutter.
func logOf(t *testing.T, width int, o transcriptOpts, calls ...adapter.ToolCall) string {
	t.Helper()
	o.cli, o.width, o.raw = "claude", width, true
	msgs := []adapter.Message{{Speaker: "Claude", Text: "Working.", Anchor: "a", Tools: calls}}
	doc := renderTranscript(NewTheme(), msgs, o, nil)
	var out []string
	for _, l := range doc.lines[2:] {
		if w := ansi.StringWidth(l); w > width {
			t.Errorf("%d cells wide at %d: %q", w, width, l)
		}
		out = append(out, strings.TrimPrefix(ansi.Strip(l), readerGutter+textIndent))
	}
	return strings.Join(out, "\n")
}

func withDiff(c adapter.ToolCall, diff string) adapter.ToolCall {
	c.SetDiff(diff)
	return c
}

func TestEveryCallHasItsOwnLine(t *testing.T) {
	lines := func(n int, format string) string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(format, i+1)
		}
		return strings.Join(out, "\n")
	}
	failed := ran("Test", true)
	failed.Output = lines(9, "line %d")
	for _, tc := range []struct {
		name  string
		calls []adapter.ToolCall
		want  string
	}{
		{"many", []adapter.ToolCall{
			ran("List the files", false),
			{Name: "Read", Summary: "/p/lexer.go"},
			{Name: "exec_command", Summary: "go vet ./..."},
			{Name: "mcp__brave__web_search", Summary: "go diff"},
			{Name: "Skill", Label: "autolearn"},
			ran("List the files", false)}, `run     List the files
read    lexer.go
run     go vet ./...
web_search  go diff
skill   autolearn
run     List the files`},
		{"a short diff", []adapter.ToolCall{withDiff(edited("/p/a.go", 0, 0), " a\n-b\n+c\n@@\n+d")},
			`edit    a.go                                       +2 −1
          a
        - b
        + c
        ⋯
        + d`},
		{"a long diff", []adapter.ToolCall{withDiff(edited("/p/a.go", 0, 0), lines(13, "+new %d"))},
			"edit    a.go                                         +13\n" +
				"        + new " + strings.ReplaceAll(lines(10, "%d"), "\n", "\n        + new ") + "\n        … 3 more lines · space"},
		{"a new file", []adapter.ToolCall{withDiff(adapter.ToolCall{Name: "Write", Files: []string{"/p/b.go"}}, lines(9, "+new %d"))},
			`write   b.go                                          +9
        + new 1
        + new 2
        + new 3
        + new 4
        … 5 more lines · space`},
		{"a failure ends in its reason", []adapter.ToolCall{failed}, `run     Test                                           ✗
        $ make Test
        … 3 more lines · space
        line 4
        line 5
        line 6
        line 7
        line 8
        line 9`},
		{"questions and answers", []adapter.ToolCall{
			{Name: "AskUserQuestion", Questions: []adapter.Question{{Text: "Which parser?", Answer: "both"}, {Text: "Commit?", Answer: "no, wait"}}},
			ran("Go on", false)}, `ask     Which parser?
        ❯ both

        Commit?
        ❯ no, wait

run     Go on`},
		{"a dismissed question", []adapter.ToolCall{
			{Name: "question", Questions: []adapter.Question{{Text: "Which parser?"}}, Failed: true, Error: "The user dismissed it"}},
			`ask     Which parser?                                  ✗
        The user dismissed it`},
		{"a plan", []adapter.ToolCall{{Name: "ExitPlanMode", Plan: "# Plan\n\n1. fix it", Output: "approved: # Plan"}, ran("Go on", false)}, `plan

# Plan

1. fix it

run     Go on`},
	} {
		if got := logOf(t, 60, transcriptOpts{cwd: "/p"}, tc.calls...); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
}

// Brief names space only where it opens something.
func TestBriefNamesTheKeyThatOpens(t *testing.T) {
	s := openTestReader(t, []adapter.Message{
		{Speaker: "You", Text: numbered(40, "line %d"), Anchor: "u"},
		{Speaker: "Claude", Text: "Looking.", Anchor: "a", Tools: []adapter.ToolCall{withDiff(edited("/p/a.go", 0, 0), numbered(60, "+row %d"))}},
		{Speaker: "Claude", Text: "Done.", Anchor: "b"},
	})
	r := s.reader
	keysTo(s, "t", "t", "g")
	if doc := document(r); strings.Count(doc, "· space") != 2 {
		t.Fatalf("want space named on the cut prompt and the count:\n%s", doc)
	}
	keysTo(s, " ")
	if doc := document(r); !strings.Contains(doc, "line 39") || !strings.Contains(doc, "more lines") || strings.Contains(doc, "· space") {
		t.Errorf("space should open the whole prompt, and not be named where it only folds:\n%s", doc)
	}
}

func TestFullShowsOutputToTheLastLine(t *testing.T) {
	call := ran("Count", false)
	call.Command = "seq 500 |\n  sort"
	call.Output = strings.Repeat("line\n", 499) + "the end"
	got := logOf(t, 60, transcriptOpts{detail: detailFull}, call)
	for _, want := range []string{"$ seq 500 |\n", "          sort\n", "        the end"} {
		if !strings.Contains(got, want) {
			t.Errorf("full lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "more line") {
		t.Error("full still cuts")
	}
}

// What an agent did before it spoke is drawn above what it said.
func TestCallsStandWhereTheyHappened(t *testing.T) {
	msgs := []adapter.Message{
		{Speaker: "You", Text: "go", Anchor: "u"},
		{Speaker: "Claude", Text: "Found it.", Anchor: "a", Before: 1, Tools: []adapter.ToolCall{ran("Look", false), ran("Fix", false)}},
		{Speaker: "Claude", Text: "", Anchor: "b", Tools: []adapter.ToolCall{ran("Test", false)}},
	}
	doc := renderTranscript(NewTheme(), msgs, transcriptOpts{cli: "claude", width: 80, raw: true}, nil)
	if got, want := ansi.Strip(strings.Join(doc.lines, "\n")), `  ❯ go

    run     Look

  ● Found it.

    run     Fix

    run     Test`; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if doc.msgLine[1] != 2 || doc.textLine[1] != 4 {
		t.Errorf("message starts on %d and speaks on %d, want 2 and 4", doc.msgLine[1], doc.textLine[1])
	}
}

func TestClickOpensOneCall(t *testing.T) {
	calls := []adapter.ToolCall{ran("First", false), ran("Second", false)}
	calls[0].Output, calls[1].Output = "output one", "output two"
	s := openTestReader(t, []adapter.Message{
		{Speaker: "You", Text: "go", Anchor: "u"}, {Speaker: "Claude", Text: "Done.", Anchor: "a", Tools: calls}})
	r := s.reader
	click := func() string {
		row := slices.IndexFunc(r.doc.lines, func(l string) bool { return strings.Contains(l, "Second") })
		if cmd := s.click(10, row-r.vp.YOffset); cmd != nil {
			s.Update(cmd())
		}
		return document(r)
	}
	if doc := click(); !strings.Contains(doc, "output two") || !strings.Contains(doc, "$ make Second") || strings.Contains(doc, "output one") {
		t.Errorf("a click should open the call under it and no other:\n%s", doc)
	}
	if doc := click(); strings.Contains(doc, "output two") {
		t.Errorf("a second click should fold it:\n%s", doc)
	}
}

// space goes one step further while something is still cut, then folds.
func TestReaderSpaceOpensInSteps(t *testing.T) {
	s := openTestReader(t, []adapter.Message{
		{Speaker: "You", Text: "go", Anchor: "u"},
		{Speaker: "Claude", Text: "Done.", Anchor: "a", Tools: []adapter.ToolCall{
			{Name: "Bash", Summary: "seq 20", Label: "Count", Output: strings.Repeat("line\n", 19) + "the end"}}},
	})
	has := func(want ...string) {
		t.Helper()
		doc := document(s.reader)
		for _, w := range []string{"$ seq 20", "more lines · space", "the end"} {
			if shown := strings.Contains(doc, w); shown != strings.Contains(strings.Join(want, "|"), w) {
				t.Errorf("%q shown: %v, want only %v:\n%s", w, shown, want, doc)
			}
		}
	}
	has()
	keysTo(s, " ")
	has("$ seq 20", "more lines · space")
	keysTo(s, " ")
	has("$ seq 20", "the end")
	keysTo(s, " ")
	has()
}

// Dates, durations and counts are the reader's: a search for a number must not
// stop at every prompt.
func TestFindSkipsThePromptFacts(t *testing.T) {
	doc := renderTranscript(NewTheme(), agentMessages(), transcriptOpts{cli: "claude", width: 100, raw: true}, nil)
	page := ansi.Strip(strings.Join(doc.lines, "\n"))
	if !strings.Contains(page, "14:02 · 7m · +2 −1") {
		t.Fatalf("no facts beside the prompt:\n%s", page)
	}
	for i, l := range doc.plain {
		if strings.Contains(l, "14:02") || strings.Contains(l, "dec 18") || strings.Contains(l, "more lines") {
			t.Errorf("line %d is searched as %q", i, l)
		}
	}
	if !strings.Contains(strings.Join(doc.plain, "\n"), "requirement 01\n") {
		t.Error("the prompt beside the facts is not searched")
	}
}

func TestPromptLinesLeaveRoomForTheFacts(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"short", []string{"short"}},
		{"", []string{""}},
		{"one two three four five six", []string{"one two", "three four five six"}},
		{"one two three\n\nnext", []string{"one two", "three", "", "next"}},
		{"\n\none\ntwo", []string{"one", "two"}},
	} {
		if got := promptLines(tc.text, 20, 10); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%q: %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestAClippedPathIsReadableOnceTheCallIsOpened(t *testing.T) {
	file := "/p/" + strings.Repeat("deep/", 12) + "giraffe_final.go"
	call := edited(file, 1, 0)
	msgs := []adapter.Message{{Speaker: "Claude", Text: "Working.", Anchor: "a", Tools: []adapter.ToolCall{call}}}
	o := transcriptOpts{cli: "claude", width: 60, raw: true, cwd: "/p"}
	doc := renderTranscript(NewTheme(), msgs, o, nil)
	if !doc.cut[0] || strings.Contains(ansi.Strip(strings.Join(doc.lines, "\n")), "giraffe_final.go") {
		t.Fatalf("a clipped call is not marked as openable:\n%s", ansi.Strip(strings.Join(doc.lines, "\n")))
	}
	o.openCalls = map[callRef]bool{{0, 0}: true}
	doc = renderTranscript(NewTheme(), msgs, o, nil)
	if !strings.Contains(ansi.Strip(strings.Join(doc.lines, "\n")), "giraffe_final.go") {
		t.Errorf("the opened call still hides the file name:\n%s", ansi.Strip(strings.Join(doc.lines, "\n")))
	}
}

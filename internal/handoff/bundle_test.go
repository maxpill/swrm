// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestTurnsAlternateStartingWithTheSeed(t *testing.T) {
	msgs := []adapter.Message{
		you("first"),
		you("<command-name>/model</command-name>"),
		you("second"),
		bot("a"),
		{Speaker: "Codex", Text: "", Tools: []adapter.ToolCall{{Name: "exec", Summary: "ls"}}},
		bot(""),
		you("unanswered"),
	}
	turns := NewBundle(adapter.Session{CLI: "codex", Title: "t"}, "Codex CLI", msgs, true).Turns()
	for i := 1; i < len(turns); i++ {
		if turns[i].User == turns[i-1].User {
			t.Fatalf("turns %d and %d are both user=%v: %+v", i-1, i, turns[i].User, turns)
		}
	}
	if !turns[0].User || !strings.HasPrefix(turns[0].Text, adapter.HandoffPrefix+"Codex CLI: t\n") {
		t.Fatalf("seed = %q", turns[0].Text)
	}
	if !strings.HasSuffix(turns[0].Text, "\n\nfirst\n\nsecond") || strings.Contains(turns[0].Text, "/model") {
		t.Errorf("leading prompts not joined onto the seed, or noise kept: %q", turns[0].Text)
	}
	if turns[1].Text != "a\n\n[tool exec] ls" {
		t.Errorf("assistant run = %q", turns[1].Text)
	}
	if n := len(turns); turns[n-2].Text != "unanswered" || turns[n-1].User || !strings.Contains(turns[n-1].Text, "had not replied") {
		t.Errorf("an unanswered last prompt must be followed by a reply saying so: %+v", turns[n-2:])
	}
}

func TestOnlyTheNewestToolCallsCarryOutput(t *testing.T) {
	var msgs []adapter.Message
	msgs = append(msgs, you("go"))
	for i := range 10 {
		msgs = append(msgs, adapter.Message{Speaker: "Claude", Text: fmt.Sprint("step ", i),
			Tools: []adapter.ToolCall{{Name: "Bash", Summary: fmt.Sprint("cmd", i), Output: fmt.Sprint("out", i)}}})
	}
	b := NewBundle(adapter.Session{CLI: "claude"}, "Claude Code", msgs, true)
	joined := ""
	for _, tt := range b.Turns() {
		joined += tt.Text + "\n"
	}
	if strings.Contains(joined, "out1\n") || !strings.Contains(joined, "out2\n") || !strings.Contains(joined, "out9\n") {
		t.Errorf("want outputs of the last %d calls only:\n%s", outputCalls, joined)
	}
	if b.OutputsCarried() != outputCalls {
		t.Errorf("OutputsCarried = %d", b.OutputsCarried())
	}
}

func TestSeedTextAccountsForWhatIsNotVerbatim(t *testing.T) {
	msgs := []adapter.Message{you("build the parser")}
	for i := range 40 {
		msgs = append(msgs, you(fmt.Sprintf("request %d", i)), bot(strings.Repeat("x", 4000)))
	}
	msgs = append(msgs, adapter.Message{Speaker: "Claude", Text: "edited", Tools: []adapter.ToolCall{{Name: "Edit", Files: []string{"/w/parser.go"}}}})
	b := NewBundle(adapter.Session{CLI: "claude", Title: "parser", Cwd: "/w", Branch: "feat/p", Model: "claude-opus-5-5"}, "Claude Code", msgs, false)
	b.DocPath = "/h/claude-x.md"
	seed := SeedText(b, true)
	for _, want := range []string{
		"Handoff from Claude Code: parser\n",
		"started in Claude Code (claude-opus-5-5) in /w on branch feat/p",
		fmt.Sprintf("except %d earlier turns", b.Omitted),
		"## Original task\n\nbuild the parser",
		"My requests in that part, in order:\n- request 0\n",
		"## Files touched\n\n- /w/parser.go",
		"/h/claude-x.md — open it only if you need a detail",
		"don't acknowledge this note",
	} {
		if !strings.Contains(seed, want) {
			t.Errorf("seed lacks %q:\n%s", want, seed)
		}
	}
	if strings.Contains(seed, "- request 39") {
		t.Error("a verbatim request is also listed as an earlier one")
	}
	b.Summary = "We wrote the lexer; the parser is next."
	if s := SeedText(b, true); !strings.Contains(s, "We wrote the lexer") || strings.Contains(s, "My requests in that part") {
		t.Error("a model summary must replace the request list")
	}
	if turns := b.Turns(); strings.Contains(turns[1].Text, "build the parser") && !turns[1].User {
		t.Error("the task was repeated as a verbatim turn after a gap")
	}
}

type shapeCLI struct {
	*memCLI
	ours, vendor adapter.Shape
	ref          bool
}

func (s shapeCLI) ShapeOf(p string) (adapter.Shape, error) {
	if p == "ref" {
		return s.vendor, nil
	}
	return s.ours, nil
}
func (s shapeCLI) ReferenceSession([]string, string) (string, bool) { return "ref", s.ref }

func TestVerifySeedReportsDriftNotAdditions(t *testing.T) {
	m := newMem("hoshape")
	turns := []adapter.SeedTurn{{User: true, Text: "seed"}, {Text: "ok"}}
	s, _ := m.Seed(context.Background(), adapter.SeedRequest{Turns: turns})
	ours := adapter.Shape{"user": {"parentUuid", "uuid"}}
	cases := []struct {
		vendor adapter.Shape
		ref    bool
		want   string
	}{
		{adapter.Shape{"user": {"parentUuid", "uuid", "brandNew"}}, true, ""},
		{adapter.Shape{"user": {"parentId", "uuid"}}, true, "user.parentUuid"},
		{nil, false, ""},
	}
	for _, c := range cases {
		err := verifySeed(context.Background(), shapeCLI{m, ours, c.vendor, c.ref}, s, turns, nil)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("vendor %v: err = %v, want %q", c.vendor, err, c.want)
		}
	}
}

// The fields the reader draws from never change what a target CLI is given.
func TestReaderOnlyToolFieldsStayOutOfTheHandoff(t *testing.T) {
	sess := adapter.Session{CLI: "claude", ID: "abc", Title: "t", Cwd: "/w"}
	texts := func(call adapter.ToolCall) []string {
		all := []adapter.Message{you("go"), {Speaker: "Claude", Text: "done", Tools: []adapter.ToolCall{call}}}
		b := NewBundle(sess, "Claude Code", all, true)
		out := []string{Render(sess, "Claude Code", all, all, 0), PromptText(b, "")}
		for _, turn := range b.Turns() {
			out = append(out, turn.Text)
		}
		return out
	}
	plain := adapter.ToolCall{Name: "Edit", Summary: "a.go", Files: []string{"a.go"}, Output: "ok"}
	full := plain
	full.Label, full.Diff, full.Added, full.Removed, full.Failed, full.Error = "Fix it", "+new", 1, 2, true, "boom"
	full.Command = "cat a.go\n"
	full.Plan, full.Questions = "# Plan", []adapter.Question{{Text: "Both?", Answer: "yes"}}
	if got, want := texts(full), texts(plain); !slices.Equal(got, want) {
		t.Errorf("handoff text changed:\n%q\nwant\n%q", got, want)
	}

	// The reader keeps more of an output than a handoff carries.
	long, cut := plain, plain
	long.Output = strings.Repeat("line of output\n", 900)
	cut.Output = adapter.TruncateOutput(long.Output)
	all := []adapter.Message{you("go"), {Speaker: "Claude", Text: "done", Tools: []adapter.ToolCall{long}}}
	if got, want := PromptText(NewBundle(sess, "Claude Code", all, false), ""),
		PromptText(NewBundle(sess, "Claude Code", []adapter.Message{you("go"), {Speaker: "Claude", Text: "done", Tools: []adapter.ToolCall{cut}}}, false), ""); got != want {
		t.Errorf("a long output changed the handoff: %d runes, want %d", len(got), len(want))
	}
	if all[1].Tools[0].Output != long.Output {
		t.Error("the caller's messages were cut")
	}
}

// A prompt's note ("stopped: …") is for the reader; the handoff reads the same
// with or without it.
func TestMessageNoteStaysOutOfTheHandoff(t *testing.T) {
	sess := adapter.Session{CLI: "codex", ID: "abc", Title: "t", Cwd: "/w"}
	texts := func(note string) []string {
		all := []adapter.Message{you("go"), {Speaker: "Codex", Text: "done"}, {Speaker: "You", Text: "again", Note: note}}
		b := NewBundle(sess, "Codex", all, true)
		out := []string{Render(sess, "Codex", all, all, 0), PromptText(b, "")}
		for _, turn := range b.Turns() {
			out = append(out, turn.Text)
		}
		return out
	}
	if got, want := texts("stopped: quota"), texts(""); !slices.Equal(got, want) {
		t.Errorf("handoff text changed:\n%q\nwant\n%q", got, want)
	}
}

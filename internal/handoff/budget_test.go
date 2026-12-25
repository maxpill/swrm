// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// Only the newest calls send their output, so the others must not push turns
// out of the tail.
func TestOutputsThatAreNotSentCostNothing(t *testing.T) {
	msgs := []adapter.Message{you("task")}
	for i := range 60 {
		m := bot(fmt.Sprint("step ", i))
		m.Tools = []adapter.ToolCall{{Name: "Bash", Summary: "go test", Output: strings.Repeat("o", 1500)}}
		msgs = append(msgs, m)
	}
	b := NewBundle(adapter.Session{CLI: "claude"}, "Claude Code", msgs, false)
	if b.Omitted != 0 {
		t.Errorf("%d turns left out of a %d byte prompt, Budget is %d", b.Omitted, len(PromptText(b, "")), Budget)
	}
	if got := newest(msgs, 20_000); len(got) != len(msgs) {
		t.Errorf("%d of %d turns sent to be summarized, though no output goes with them", len(got), len(msgs))
	}
}

// Linux takes at most 128 KiB in one argument.
func TestThePromptFormFitsInOneArgument(t *testing.T) {
	short := []adapter.Message{you("task")}
	for range 5000 {
		short = append(short, bot("ok"), you("go on"))
	}

	wide := []adapter.Message{you(strings.Repeat("題", 50_000))}
	for range 40 {
		wide = append(wide, you(strings.Repeat("字", 400)), bot("好"))
	}
	wide = append(wide, you(strings.Repeat("問", 50_000)))
	for range 40 {
		wide = append(wide, bot(strings.Repeat("答", 4000)))
	}

	for name, msgs := range map[string][]adapter.Message{
		"short turns":  short,
		"wide letters": wide,
	} {
		t.Run(name, func(t *testing.T) {
			b := NewBundle(adapter.Session{CLI: "claude"}, "Claude Code", msgs, false)
			if n := len(PromptText(b, "")); n >= 128<<10 || n < Budget/2 {
				t.Errorf("the prompt is %d bytes, Budget is %d", n, Budget)
			}
			tail := 0
			for _, turn := range b.Turns()[1:] {
				tail += len(turn.Text)
			}
			if tail > Budget {
				t.Errorf("the written turns hold %d bytes, Budget is %d", tail, Budget)
			}
		})
	}
}

// What a long message ends with is usually the question about what was pasted
// above it.
func TestACutMessageKeepsBothEnds(t *testing.T) {
	const opening, question = "Here is the build log.", "Which of these steps failed first?"
	long := opening + "\n" + strings.Repeat("log line\n", 50_000) + question
	var work []adapter.Message
	for range 40 {
		work = append(work, bot(strings.Repeat("w", Budget/10)))
	}
	seed := func(msgs ...adapter.Message) string {
		b := NewBundle(adapter.Session{CLI: "claude"}, "Claude Code", msgs, false)
		b.DocPath = "/h/claude-x.md"
		return SeedText(b, true)
	}
	section := func(doc, heading string) string {
		_, rest, _ := strings.Cut(doc, heading+"\n\n")
		text, _, _ := strings.Cut(rest, "\n\n## ")
		return text
	}
	kept, _ := Select([]adapter.Message{you("task"), bot("a"), you(long), bot("because")}, false)
	for name, got := range map[string]string{
		"in the tail":                kept[2].Text,
		"as the last request":        section(seed(append([]adapter.Message{you("task"), bot("a"), you(long)}, work...)...), "## Last request"),
		"as the task":                section(seed(append([]adapter.Message{you(long), bot("a"), you("go on")}, work...)...), "## Original task"),
		"as a task to summarize":     newest([]adapter.Message{you(long), bot("a"), bot("b")}, 20_000)[0].Text,
		"as the newest to be summed": newest([]adapter.Message{you("task"), bot(long)}, 20_000)[1].Text,
	} {
		if !strings.HasPrefix(got, opening) || !strings.HasSuffix(strings.TrimSpace(got), question) {
			t.Errorf("%s: starts %.30q, ends %q", name, got, got[max(0, len(got)-40):])
		}
		if !strings.Contains(got, "the middle of this message is cut") {
			t.Errorf("%s: nothing says it was cut", name)
		}
		if transcript := strings.Contains(got, "the full transcript"); transcript != !strings.Contains(name, "summ") {
			t.Errorf("%s: names the transcript: %v", name, transcript)
		}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// queuedLine is a message sent while Claude worked: an attachment in the
// parentUuid chain, not a user record.
func queuedLine(uuid, parent, mode, origin, text string) string {
	return `{"type":"attachment","uuid":"` + uuid + `","parentUuid":"` + parent + `","timestamp":"2026-10-12T10:00:05Z","attachment":{"type":"queued_command",` +
		`"commandMode":"` + mode + `","prompt":"` + text + `","origin":{"kind":"` + origin + `"},"humanTurn":true}}`
}

func linkedUser(uuid, parent, text string) string {
	return `{"type":"user","uuid":"` + uuid + `","parentUuid":"` + parent + `","cwd":"/a/b","timestamp":"2026-10-12T10:00:00Z","message":{"role":"user","content":"` + text + `"}}`
}

func linkedReply(uuid, parent, part string) string {
	return `{"type":"assistant","uuid":"` + uuid + `","parentUuid":"` + parent + `","timestamp":"2026-10-12T10:00:03Z","message":{"role":"assistant","content":[` + part + `]}}`
}

const ranTests = `{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./..."}}`

func said(text string) string { return `{"type":"text","text":"` + text + `"}` }

func turnsOf(t *testing.T, a *Adapter, s adapter.Session) []string {
	t.Helper()
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	var got, texts []string
	for _, m := range msgs {
		got = append(got, m.Speaker+"@"+m.Anchor+" "+m.Text)
		texts = append(texts, m.Text)
	}
	if s.MessageCount != len(msgs) {
		t.Errorf("MessageCount = %d, Messages = %d", s.MessageCount, len(msgs))
	}
	tr, err := a.Transcript(context.Background(), s)
	if err != nil || tr != strings.Join(texts, "\n")+"\n" {
		t.Errorf("Transcript = %q, %v; want the same turns as Messages %q", tr, err, texts)
	}
	return got
}

func TestPromptQueuedWhileClaudeWorksIsATurn(t *testing.T) {
	a, _ := writeSession(t, "p",
		linkedUser("u1", "s0", "fix the parser"),
		linkedReply("a1", "u1", ranTests),
		`{"type":"user","uuid":"r1","parentUuid":"a1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
		queuedLine("q1", "r1", "prompt", "human", "also update the changelog"),
		queuedLine("q2", "q1", "prompt", "peer", "a note from another agent"),
		queuedLine("q3", "q2", "task-notification", "task-notification", "a background task finished"),
		`{"type":"attachment","uuid":"x1","parentUuid":"q3","attachment":{"type":"file","origin":"disk","prompt":7,"commandMode":["prompt"]}}`,
		linkedReply("a2", "x1", said("Both are done.")),
		queuedLine("q4", "a2", "prompt", "human", "ship it"),
	)
	want := []string{"You@u1 fix the parser", "You@q1 also update the changelog", "Claude@a2 Both are done.", "You@q4 ship it"}
	if got := turnsOf(t, a, listOne(t, a)); !slices.Equal(got, want) {
		t.Errorf("turns = %q, want %q", got, want)
	}
}

func TestQueuedPromptNamesAnUntitledSession(t *testing.T) {
	a, _ := writeSession(t, "p",
		linkedUser("u1", "s0", "<command-name>/review</command-name>"),
		linkedReply("a1", "u1", ranTests),
		queuedLine("q1", "a1", "prompt", "human", "look at the retry loop first"),
	)
	if s := listOne(t, a); s.Title != "look at the retry loop first" || s.MessageCount != 1 {
		t.Errorf("title %q, count %d", s.Title, s.MessageCount)
	}
}

// Claude Code delivers a queued prompt again, as a user record, when its turn
// was interrupted before any work. The same words sent twice with work in
// between are two prompts.
func TestQueuedPromptDeliveredTwiceIsOneTurn(t *testing.T) {
	const interrupted = `{"type":"user","uuid":"i1","parentUuid":"q1","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`
	thought := linkedReply("th", "q1", `{"type":"thinking","thinking":"hm"}`)
	for _, tc := range []struct {
		name  string
		lines []string
		want  []string
	}{
		{"again after an interruption", []string{
			linkedUser("u1", "s0", "fix the parser"), linkedReply("a1", "u1", said("On it.")),
			queuedLine("q1", "a1", "prompt", "human", "use the new lexer"), thought, interrupted,
			linkedUser("u2", "i1", "use the new lexer"), linkedReply("a2", "u2", said("Switched.")),
		}, []string{"You@u1 fix the parser", "Claude@a1 On it.", "You@u2 use the new lexer", "Claude@a2 Switched."}},
		{"the second one abandoned", []string{
			linkedUser("u1", "s0", "fix the parser"), linkedReply("a1", "u1", said("On it.")),
			queuedLine("q1", "a1", "prompt", "human", "use the new lexer"), interrupted,
			linkedUser("u2", "i1", "use the new lexer"), linkedUser("u3", "i1", "never mind"), linkedReply("a2", "u3", said("Fine.")),
		}, []string{"You@u1 fix the parser", "Claude@a1 On it.", "You@q1 use the new lexer", "You@u3 never mind", "Claude@a2 Fine."}},
		{"work in between", []string{
			linkedUser("u1", "s0", "continue"), linkedReply("a1", "u1", ranTests),
			queuedLine("q1", "a1", "prompt", "human", "continue"), linkedReply("a2", "q1", said("Done.")),
		}, []string{"You@u1 continue", "You@q1 continue", "Claude@a2 Done."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := writeSession(t, "p", tc.lines...)
			if got := turnsOf(t, a, listOne(t, a)); !slices.Equal(got, tc.want) {
				t.Errorf("turns = %q, want %q", got, tc.want)
			}
		})
	}
}

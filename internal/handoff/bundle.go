// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// outputCalls is how many of the newest tool calls carry their output: enough
// to show what the last steps saw (a failing test, a diff), not every listing.
const outputCalls = 8

// Bundle is a conversation ready to continue elsewhere. It is built once from
// any adapter's Messages and knows nothing of any CLI's storage, so every
// writer, the prompt path and the preview read the same thing.
type Bundle struct {
	Session adapter.Session
	Source  string // the source CLI's display name
	All     []adapter.Message
	Kept    []adapter.Message // what Select keeps verbatim
	Omitted int
	// Summary replaces the deterministic account of the omitted turns when a
	// model wrote one; SummaryBy names it.
	Summary   string
	SummaryBy string
	DocPath   string // the full transcript, for details the bundle leaves out
}

// NewBundle selects the turns to carry verbatim: everything when full,
// otherwise the task and the newest turns that fit Budget.
func NewBundle(sess adapter.Session, srcName string, msgs []adapter.Message, full bool) Bundle {
	if srcName == "" {
		srcName = sess.CLI
	}
	msgs = trimOutputs(msgs)
	kept, omitted := Select(msgs, full)
	return Bundle{Session: sess, Source: srcName, All: msgs, Kept: kept, Omitted: omitted}
}

// trimOutputs cuts tool outputs to what a handoff carries. Messages keeps more
// of them, for the reader.
func trimOutputs(msgs []adapter.Message) []adapter.Message {
	out := slices.Clone(msgs)
	for i := range out {
		out[i].Tools = slices.Clone(out[i].Tools)
		for j := range out[i].Tools {
			out[i].Tools[j].Output = adapter.TruncateOutput(out[i].Tools[j].Output)
		}
	}
	return out
}

// tail is the verbatim part that follows the seed: Kept without the task when
// Select only put it there to stand in front of a gap — the seed carries it.
func (b Bundle) tail() []adapter.Message {
	if _, gap := positions(b.All, b.Kept); gap == 1 && b.Omitted > 0 {
		return b.Kept[1:]
	}
	return b.Kept
}

// Title is the original conversation's title, or a stand-in.
func (b Bundle) Title() string {
	if t := oneLine(b.Session.Title); t != "" {
		return t
	}
	return "(untitled session)"
}

// Turns is the conversation as a native session holds it: the seed, then the
// tail, alternating strictly. A user turn the source drops as noise is
// dropped here too, so the target's reader sees the turns it was given; a run
// of turns by one side is joined; a final unanswered prompt gets a reply
// saying so, since some CLIs refuse a history that ends on the user. Tools
// held on a prompt are work done after it that no reply carried (a session
// cut off mid-run), so they become the assistant turn that follows it.
func (b Bundle) Turns() []adapter.SeedTurn {
	turns := []adapter.SeedTurn{{User: true, Text: SeedText(b, true)}}
	add := func(user bool, text string) {
		if text == "" {
			return
		}
		if last := &turns[len(turns)-1]; last.User == user {
			last.Text += "\n\n" + text
			return
		}
		turns = append(turns, adapter.SeedTurn{User: user, Text: text})
	}
	tail := b.tail()
	withOutput := toolsWithOutput(tail)
	for _, m := range tail {
		user := m.Speaker == userSpeaker
		text := strings.TrimSpace(m.Text)
		if !user {
			add(false, renderTools(text, m.Tools, withOutput))
			continue
		}
		if !adapter.IsNoisePrompt(text) {
			add(true, text)
		}
		add(false, renderTools("", m.Tools, withOutput))
	}
	if turns[len(turns)-1].User {
		turns = append(turns, adapter.SeedTurn{Text: "(I had not replied to this yet when the conversation moved here.)"})
	}
	return turns
}

// toolsWithOutput marks, per message, how many of its trailing calls are
// among the newest outputCalls of the tail.
func toolsWithOutput(tail []adapter.Message) map[*adapter.ToolCall]bool {
	marked := map[*adapter.ToolCall]bool{}
	left := outputCalls
	for i := len(tail) - 1; i >= 0 && left > 0; i-- {
		for j := len(tail[i].Tools) - 1; j >= 0 && left > 0; j-- {
			marked[&tail[i].Tools[j]] = true
			left--
		}
	}
	return marked
}

// renderTools appends a turn's tool activity as text: no CLI can replay
// another's tool calls, so they travel as the record of what was done.
func renderTools(text string, tools []adapter.ToolCall, withOutput map[*adapter.ToolCall]bool) string {
	var b strings.Builder
	b.WriteString(text)
	for i := range tools {
		t := &tools[i]
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[tool " + t.Name + "]")
		if s := oneLine(t.Summary); s != "" {
			b.WriteString(" " + s)
		}
		if withOutput[t] && strings.TrimSpace(t.Output) != "" {
			b.WriteString("\n[output]\n" + strings.TrimSpace(t.Output) + "\n[/output]")
		}
	}
	return b.String()
}

// OutputsCarried counts the tool outputs the bundle sends.
func (b Bundle) OutputsCarried() int {
	n := 0
	tail := b.tail()
	for t := range toolsWithOutput(tail) {
		if strings.TrimSpace(t.Output) != "" {
			n++
		}
	}
	return n
}

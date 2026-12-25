// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"fmt"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

const (
	earlierPrompts = 30
	earlierRunes   = 300
	filesListed    = 50
	// lastRequestRunes bounds the last request, the task and any message over
	// Budget on its own.
	lastRequestRunes = 8000
)

// SeedText opens the continued conversation. Its framing follows the CLIs' own
// compaction: say whose work came before, give a structured account of what
// is not verbatim, and tell the model to carry on rather than acknowledge or
// review — a transcript handed over as a document to read is what made models
// summarize it, start over or ask what to do. native means the turns follow
// as real turns; otherwise they follow in this same message.
func SeedText(b Bundle, native bool) string {
	var w strings.Builder
	s := b.Session
	fmt.Fprintf(&w, "%s%s: %s\n", adapter.HandoffPrefix, b.Source, b.Title())
	fmt.Fprintf(&w, "This conversation started in %s", b.Source)
	if s.Model != "" {
		fmt.Fprintf(&w, " (%s)", s.Model)
	}
	if s.Cwd != "" {
		fmt.Fprintf(&w, " in %s", s.Cwd)
	}
	if s.Branch != "" {
		fmt.Fprintf(&w, " on branch %s", s.Branch)
	}
	w.WriteString(". I'm the same user, continuing it here with you.\n")
	if native {
		w.WriteString("The turns after this message are that conversation")
	} else {
		w.WriteString("That conversation is below, inside <turn> tags")
	}
	if b.Omitted > 0 {
		fmt.Fprintf(&w, ", except %d earlier turns accounted for here", b.Omitted)
	}
	w.WriteString(". The assistant turns, and the [tool …] lines in them, are work the previous agent already did in this repository; tool output is cut to its start and end.\n")

	if b.Omitted > 0 {
		if task := Task(b.All); task != "" {
			fmt.Fprintf(&w, "\n## Original task\n\n%s\n", cutMiddle(task, lastRequestRunes, inTranscript))
		}
		w.WriteString("\n## Earlier conversation\n\n")
		if strings.TrimSpace(b.Summary) != "" {
			w.WriteString(strings.TrimSpace(b.Summary) + "\n")
		} else {
			w.WriteString(earlierPromptsText(b))
		}
		if i := lastUser(b.All); i >= 0 && !inKept(b, i) && i != firstUser(b.All) {
			if last := LastRequest(b.All); last != "" && !adapter.IsNoisePrompt(last) {
				fmt.Fprintf(&w, "\n## Last request\n\n%s\n", cutMiddle(last, lastRequestRunes, inTranscript))
			}
		}
	}
	if files := filesTouched(b.All); len(files) > 0 {
		w.WriteString("\n## Files touched\n\n")
		for i, f := range files {
			if i == filesListed {
				fmt.Fprintf(&w, "- … and %d more\n", len(files)-filesListed)
				break
			}
			fmt.Fprintf(&w, "- %s\n", f)
		}
	}
	if b.DocPath != "" {
		fmt.Fprintf(&w, "\n## Full transcript\n\n%s — open it only if you need a detail that isn't here.\n", b.DocPath)
	}
	w.WriteString("\nContinue as if the break never happened: don't acknowledge this note or recap it. The repository may have changed since, so check git status / git diff before acting on the next request, and don't redo work that is already done.")
	return w.String()
}

// earlierPromptsText is the deterministic account of the omitted turns: what
// the user asked, in order. Requests carry the thread of a conversation; the
// replies to them are in the transcript file.
func earlierPromptsText(b Bundle) string {
	var prompts []string
	first := firstUser(b.All)
	for i, m := range b.All {
		if m.Speaker != userSpeaker || i == first || inKept(b, i) {
			continue
		}
		if t := oneLine(m.Text); t != "" && !adapter.IsNoisePrompt(m.Text) {
			prompts = append(prompts, capRunes(t, earlierRunes))
		}
	}
	if len(prompts) == 0 {
		return "No other requests were made in that part.\n"
	}
	var w strings.Builder
	w.WriteString("My requests in that part, in order:\n")
	if len(prompts) > earlierPrompts {
		fmt.Fprintf(&w, "- (%d earlier requests not listed)\n", len(prompts)-earlierPrompts)
		prompts = prompts[len(prompts)-earlierPrompts:]
	}
	for _, p := range prompts {
		fmt.Fprintf(&w, "- %s\n", p)
	}
	return w.String()
}

// inKept reports whether All[i] is carried verbatim. Select keeps a suffix of
// All, plus the task in front of it.
func inKept(b Bundle, i int) bool {
	return i >= len(b.All)-len(b.tail())
}

// promptTurn is m inside PromptText. A written session holds the same text
// without the tags.
func promptTurn(m adapter.Message, withOutput map[*adapter.ToolCall]bool) string {
	turn := func(speaker, text string) string {
		if text == "" {
			return ""
		}
		return "\n<turn speaker=\"" + speaker + "\">\n" + neutralize(text) + "\n</turn>\n"
	}
	text := strings.TrimSpace(m.Text)
	if m.Speaker != userSpeaker {
		return turn("assistant", renderTools(text, m.Tools, withOutput))
	}
	return turn("user", text) + turn("assistant", renderTools("", m.Tools, withOutput))
}

// PromptText is the single message for a target that cannot hold a written
// session: the seed, the tail as tagged turns, then what to do now.
func PromptText(b Bundle, note string) string {
	var w strings.Builder
	w.WriteString(SeedText(b, false))
	w.WriteString("\n\n## Conversation\n")
	tail := b.tail()
	withOutput := toolsWithOutput(tail)
	for _, m := range tail {
		w.WriteString(promptTurn(m, withOutput))
	}
	if note = strings.TrimSpace(note); note != "" {
		fmt.Fprintf(&w, "\n%s", note)
	} else {
		w.WriteString("\nReply with one short line naming where we left off, then wait for my next message.")
	}
	return w.String()
}

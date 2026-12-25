// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Task and LastRequest are the first and last user messages of a conversation.
func Task(all []adapter.Message) string {
	if i := firstUser(all); i >= 0 {
		return strings.TrimSpace(all[i].Text)
	}
	return ""
}

func LastRequest(all []adapter.Message) string {
	if i := lastUser(all); i >= 0 {
		return strings.TrimSpace(all[i].Text)
	}
	return ""
}

func filesTouched(all []adapter.Message) []string {
	var files []string
	for _, m := range all {
		for _, t := range m.Tools {
			for _, f := range t.Files {
				if f != "" && !slices.Contains(files, f) {
					files = append(files, f)
				}
			}
		}
	}
	return files
}

// neutralize stops a message from closing the turn it sits in or opening a
// forged one.
var neutralizer = strings.NewReplacer("</turn", `<\/turn`, "<turn", `<\turn`)

func neutralize(s string) string { return neutralizer.Replace(s) }

// Render builds the handoff document from the turns of all at kept's
// positions. Message text stays inside <turn> tags so a "##" in a message
// cannot be mistaken for one of the document's own headings.
func Render(sess adapter.Session, srcName string, all, kept []adapter.Message, omitted int) string {
	var b strings.Builder
	title := sess.Title
	if title == "" {
		title = "(untitled session)"
	}
	fmt.Fprintf(&b, "# Handoff: %s\n\n", oneLine(title))
	fmt.Fprintf(&b, "- source: %s, session %s\n", srcName, sess.ID)
	if sess.Cwd != "" {
		fmt.Fprintf(&b, "- project: %s\n", sess.Cwd)
	}
	if sess.Branch != "" {
		fmt.Fprintf(&b, "- branch: %s\n", sess.Branch)
	}
	if sess.Model != "" {
		fmt.Fprintf(&b, "- model: %s\n", sess.Model)
	}
	if !sess.LastActiveAt.IsZero() {
		fmt.Fprintf(&b, "- last active: %s\n", sess.LastActiveAt.Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "- messages: %d of %d kept\n", len(kept), len(all))
	if omitted > 0 {
		fmt.Fprintf(&b, "- omitted: %d\n", omitted)
	}

	task := Task(all)
	if task != "" {
		fmt.Fprintf(&b, "\n## Original task\n\n%s\n", task)
	}
	if files := filesTouched(all); len(files) > 0 {
		b.WriteString("\n## Files touched\n\n")
		for _, f := range files {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}

	b.WriteString("\n## Conversation\n")
	idx, gapBefore := positions(all, kept)
	for j := range kept {
		m := all[idx[j]-1] // uncut: Select may have shortened kept's copy
		if j == gapBefore && omitted > 0 {
			fmt.Fprintf(&b, "\n<omitted turns=\"%d\"/>\n", omitted)
		}
		fmt.Fprintf(&b, "\n<turn n=\"%d\" speaker=%q", idx[j], m.Speaker)
		if !m.At.IsZero() {
			fmt.Fprintf(&b, " at=%q", m.At.Format(time.RFC3339))
		}
		text := neutralize(strings.TrimRight(m.Text, "\n"))
		if task != "" && m.Speaker == "You" && strings.TrimSpace(m.Text) == task {
			text = "(the original task above)"
		}
		fmt.Fprintf(&b, ">\n%s\n", text)
		for _, t := range m.Tools {
			line := "- " + t.Name
			if sum := oneLine(t.Summary); sum != "" {
				line += ": " + sum
			}
			fmt.Fprintf(&b, "%s\n", neutralize(line))
		}
		b.WriteString("</turn>\n")
	}

	if last := LastRequest(all); last != "" && last != task {
		fmt.Fprintf(&b, "\n## Last request\n\n%s\n", last)
	}
	return b.String()
}

// inTranscript is where cutMiddle says the whole message is: every handoff
// writes the transcript first, and the seed names its path.
const inTranscript = "; the full transcript has all of it"

// cutMiddle bounds s to n runes and keeps both ends, since a pasted log
// usually sits between a message's opening and its question.
func cutMiddle(s string, n int, where string) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	mark := []rune("\n\n[… the middle of this message is cut" + where + " …]\n\n")
	n -= len(mark)
	return string(r[:n/2]) + string(mark) + string(r[len(r)-(n-n/2):])
}

func capRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

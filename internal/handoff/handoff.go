// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package handoff carries a conversation from one CLI into a fresh session of
// another: pick the turns worth sending, render them, write the file, build
// the launch.
package handoff

import (
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// Budget is how many bytes of turns a tail handoff carries.
const Budget = 60_000

const userSpeaker = "You"

// cost is what m takes up in a handoff. Bytes, because the prompt form is one
// argument and the OS limits those in bytes.
func cost(m adapter.Message, withOutput map[*adapter.ToolCall]bool) int {
	return len(promptTurn(m, withOutput))
}

func firstUser(msgs []adapter.Message) int {
	for i, m := range msgs {
		if m.Speaker == userSpeaker {
			return i
		}
	}
	return -1
}

func lastUser(msgs []adapter.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Speaker == userSpeaker {
			return i
		}
	}
	return -1
}

// Select keeps everything when full. Otherwise it keeps the first user message
// (the task) and the newest turns that fit Budget, never fewer than from the
// last user message on unless that span alone exceeds Budget; then the newest
// turns that fit, and at least the final one, are kept and the seed carries
// the last request. A message over Budget on its own, and the task, are cut
// to lastRequestRunes first. omitted counts every turn left out.
func Select(msgs []adapter.Message, full bool) (kept []adapter.Message, omitted int) {
	if full || len(msgs) == 0 {
		return msgs, 0
	}
	withOutput := toolsWithOutput(msgs)
	msgs = capOversized(msgs, withOutput)
	first, last := firstUser(msgs), lastUser(msgs)
	floor := last
	if floor < 0 {
		floor = len(msgs) - 1
	}
	span := 0
	for _, m := range msgs[floor:] {
		span += cost(m, withOutput)
	}
	over := span > Budget
	// The seed quotes the task and the last request when the tail lacks them.
	var task adapter.Message
	quotedTask, quotedLast := 0, 0
	if first >= 0 {
		task = msgs[first]
		task.Text = cutMiddle(task.Text, lastRequestRunes, inTranscript)
		quotedTask = len(task.Text)
	}
	if last > first {
		quotedLast = len(cutMiddle(msgs[last].Text, lastRequestRunes, inTranscript))
	}
	start, used := len(msgs), 0
	for i := len(msgs) - 1; i >= 0; i-- {
		budget := Budget
		if i > first {
			budget -= quotedTask
		}
		if i > last {
			budget -= quotedLast
		}
		c := cost(msgs[i], withOutput)
		if (i < floor || over) && used+c > budget && i < len(msgs)-1 {
			break
		}
		used += c
		start = i
	}
	if first >= 0 && first < start {
		kept = append(kept, task)
	}
	kept = append(kept, msgs[start:]...)
	return kept, len(msgs) - len(kept)
}

// capOversized cuts the text of every message over Budget on its own, so one
// pasted log neither overruns argv in prompt mode nor pushes the rest of the
// tail out. msgs is copied only when something is cut.
func capOversized(msgs []adapter.Message, withOutput map[*adapter.ToolCall]bool) []adapter.Message {
	var out []adapter.Message
	for i, m := range msgs {
		if cost(m, withOutput) <= Budget {
			continue
		}
		if out == nil {
			out = slices.Clone(msgs)
		}
		out[i].Text = cutMiddle(m.Text, lastRequestRunes, inTranscript)
	}
	if out == nil {
		return msgs
	}
	return out
}

// positions maps each kept turn to its 1-based index in all, and reports the
// kept position the gap sits before (-1 when there is none). Select keeps the
// task ahead of the tail, so the gap is either right after the task or, when
// only turns before the task were dropped, ahead of everything.
func positions(all, kept []adapter.Message) (idx []int, gapBefore int) {
	idx = make([]int, len(kept))
	gapBefore = -1
	base := len(all) - len(kept)
	if f := firstUser(all); len(kept) > 0 && f >= 0 && f < base {
		idx[0], gapBefore, base = f+1, 1, base+1
		for j := 1; j < len(kept); j++ {
			idx[j] = base + j
		}
		return idx, gapBefore
	}
	if base > 0 {
		gapBefore = 0
	}
	for j := range kept {
		idx[j] = base + j + 1
	}
	return idx, gapBefore
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

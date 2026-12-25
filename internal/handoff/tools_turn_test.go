// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A session cut off mid-run (out of quota, the usual reason to hand off)
// holds its tool work on the last prompt: it must travel as the reply.
func TestToolsAfterAnUnansweredPromptTravelAsTheReply(t *testing.T) {
	last := you("finish the migration")
	last.Tools = []adapter.ToolCall{{Name: "Edit", Summary: "db/migrate.go", Output: "ok"}}
	msgs := []adapter.Message{you("start the migration"), bot("started"), last}
	b := Bundle{Session: adapter.Session{CLI: "claude", ID: "x"}, Source: "Claude Code", All: msgs, Kept: msgs}

	turns := b.Turns()
	end := turns[len(turns)-1]
	if end.User || !strings.Contains(end.Text, "[tool Edit] db/migrate.go") || strings.Contains(end.Text, "had not replied") {
		t.Fatalf("last turn = %+v; want the held tools as the assistant's reply", end)
	}
	if prev := turns[len(turns)-2]; !prev.User || strings.Contains(prev.Text, "[tool") {
		t.Fatalf("prompt turn = %+v; tools must stay off the user turn", prev)
	}
	if p := PromptText(b, ""); !strings.Contains(p, "<turn speaker=\"assistant\">\n[tool Edit] db/migrate.go") {
		t.Fatalf("prompt text lost the held tools:\n%s", p)
	}
}

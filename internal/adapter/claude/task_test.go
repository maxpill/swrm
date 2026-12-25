// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func TestTask(t *testing.T) {
	conformance.Task(t, New(), "0d6c2b3c-93d4-4a1a-b44c-4239eb95e46c", "PLUM")
	spec, _ := New().TaskCommand(adapter.TaskOptions{Dir: "/w"})
	if got := strings.Join(spec.Args, " "); !strings.Contains(got, "--tools Read,Grep,Glob --strict-mcp-config") {
		t.Errorf("a read-only task keeps other tools: %s", got)
	}
}

func TestTaskFailures(t *testing.T) {
	for line, want := range map[string]string{
		`{"type":"result","subtype":"success","is_error":true,"result":"Credit balance is too low"}`:              "Credit balance is too low",
		`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No conversation found"]}`: "No conversation found",
		`{"type":"result","subtype":"error_max_turns"}`:                                                           "error_max_turns",
	} {
		if ev := New().ParseTaskEvent([]byte(line)); !ev.Done || strings.TrimSpace(ev.Err) != want {
			t.Errorf("%s: %+v", line, ev)
		}
	}
	sub := `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"content":[{"type":"text","text":"sub-agent"}]}}`
	if ev := New().ParseTaskEvent([]byte(sub)); ev.Text != "" {
		t.Errorf("a sub-agent's text read as the answer: %+v", ev)
	}
}

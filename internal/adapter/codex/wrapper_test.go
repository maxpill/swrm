// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"testing"
)

func wrapperCall(id, js string) string {
	return `{"timestamp":"2026-12-15T10:00:01.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"` + id + `","name":"exec","input":"` + js + `"}}`
}

func wrapperOut(id, text string) string {
	return `{"timestamp":"2026-12-15T10:00:02.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"` + id + `","output":[{"type":"input_text","text":"` + text + `"}]}}`
}

// A wrapper with no recorded tool item stays on the page.
func TestExecWrapperWithoutAToolItemStaysOnThePage(t *testing.T) {
	lines := currentRollout(newID)
	// e1 keeps its CommandExecution; e2 and e3 have none; e4 only said it was
	// running and its item lands later.
	extra := []string{
		wrapperCall("e2", `const r = await tools.exec_command({cmd:\"ls docs\"});`),
		wrapperOut("e2", "Script completed\\nOutput:\\nREADME.md"),
		wrapperCall("e3", `const r = await tools.exec_command({cmd:\"false\"});`),
		wrapperOut("e3", "Script failed\\nboom"),
		wrapperCall("e4", `const r = await tools.exec_command({cmd:\"sleep 9\"});`),
		wrapperOut("e4", "Script running with cell ID 7"),
		icLine(`{"type":"CommandExecution","id":"exec-4","command":["/bin/zsh","-lc","sleep 9"],"aggregated_output":"done","status":"completed"}`),
	}
	i := 9 // before the agent's question
	lines = append(lines[:i], append(extra, lines[i:]...)...)
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-12-15T10-00-00-"+newID+".jsonl", lines...)
	s := listByID(t, home)[newID]
	msgs, err := (&Adapter{Home: home}).Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if s.MessageCount != len(msgs) {
		t.Errorf("count %d, turns %d", s.MessageCount, len(msgs))
	}
	var sums []string
	var failed int
	for _, m := range msgs {
		for _, tc := range m.Tools {
			sums = append(sums, tc.Summary)
			if tc.Failed {
				failed++
			}
		}
	}
	want := []string{"cat plan.md", "ls docs", "false", "sleep 9"}
	if len(sums) != len(want) {
		t.Fatalf("tools = %v, want %v", sums, want)
	}
	for i := range want {
		if sums[i] != want[i] {
			t.Errorf("tool %d = %q, want %q", i, sums[i], want[i])
		}
	}
	if failed != 1 {
		t.Errorf("failed = %d, want the failed script", failed)
	}
}

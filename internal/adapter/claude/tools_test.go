// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestMessagesFoldToolActivity(t *testing.T) {
	const early = `{"type":"assistant","uuid":"t0","message":{"role":"assistant","content":[{"type":"tool_use","id":"x","name":"Read","input":{"file_path":"/a/early.go"}}]}}`
	const tool = `{"type":"assistant","uuid":"t1","message":{"role":"assistant","content":[{"type":"tool_use","id":"y","name":"Bash","input":{"command":"go test ./...","description":"run"}}]}}`
	const mixed = `{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"text","text":"patching"},{"type":"tool_use","id":"z","name":"Edit","input":{"file_path":"/a/b.go","old_string":"x","new_string":"y"}}]}}`
	const trailing = `{"type":"assistant","uuid":"t3","message":{"role":"assistant","content":[{"type":"tool_use","id":"w","name":"Write","input":{"file_path":"/a/new.go","content":"package a"}}]}}`
	const side = `{"type":"assistant","uuid":"s1","isSidechain":true,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"rm -rf x"}}]}}`
	const result = `{"type":"user","uuid":"r1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"y","content":"ok"}]}}`
	a1 := `{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"running tests"}]}}`

	withTools, _ := writeSession(t, "p", early, userPrompt, a1, tool, side, result, mixed, trailing)
	without, _ := writeSession(t, "p", userPrompt, a1, `{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"text","text":"patching"}]}}`)

	got := messagesOf(t, withTools)
	want := messagesOf(t, without)
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i].Anchor != want[i].Anchor || got[i].Text != want[i].Text || got[i].Speaker != want[i].Speaker {
			t.Errorf("message %d differs: %#v vs %#v", i, got[i], want[i])
		}
	}
	names := func(m adapter.Message) []string {
		var n []string
		for _, tc := range m.Tools {
			n = append(n, tc.Name+":"+tc.Summary)
		}
		return n
	}
	if g := names(got[0]); !slices.Equal(g, []string{"Read:/a/early.go"}) {
		t.Errorf("first turn tools = %v", g)
	}
	if g := names(got[1]); !slices.Equal(g, []string{"Bash:go test ./..."}) {
		t.Errorf("second turn tools = %v", g)
	}
	if g := names(got[2]); !slices.Equal(g, []string{"Edit:/a/b.go", "Write:/a/new.go"}) {
		t.Errorf("last turn tools = %v", g)
	}
	if f := got[2].Tools[0].Files; !slices.Equal(f, []string{"/a/b.go"}) {
		t.Errorf("Edit files = %v", f)
	}
	if f := got[2].Tools[1].Files; !slices.Equal(f, []string{"/a/new.go"}) {
		t.Errorf("Write files = %v", f)
	}
}

func messagesOf(t *testing.T, a *Adapter) []adapter.Message {
	t.Helper()
	msgs, err := a.Messages(context.Background(), listOne(t, a))
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestMessagesCarryToolOutputs(t *testing.T) {
	const calls = `{"type":"assistant","uuid":"t1","message":{"role":"assistant","content":[{"type":"tool_use","id":"y","name":"Bash","input":{"command":"go test ./..."}},{"type":"tool_use","id":"z","name":"Read","input":{"file_path":"/a/b.go"}},{"type":"tool_use","id":"q","name":"Grep","input":{"pattern":"x"}}]}}`
	const res1 = `{"type":"user","uuid":"r1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"y","content":"FAIL: TestLogin"}]}}`
	const res2 = `{"type":"user","uuid":"r2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"z","content":[{"type":"text","text":"package a"},{"type":"image","source":{}}]}]}}`
	a1 := `{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"the login test fails"}]}}`
	got := messagesOf(t, mustSession(t, userPrompt, calls, res1, res2, a1))
	tools := got[len(got)-1].Tools
	if len(tools) != 3 {
		t.Fatalf("tools = %+v", tools)
	}
	if tools[0].Output != "FAIL: TestLogin" || tools[1].Output != "package a" || tools[2].Output != "" {
		t.Errorf("outputs = %q / %q / %q", tools[0].Output, tools[1].Output, tools[2].Output)
	}
}

func mustSession(t *testing.T, lines ...string) *Adapter {
	t.Helper()
	a, _ := writeSession(t, "p", lines...)
	return a
}

func TestMessagesCarryAnswersToQuestions(t *testing.T) {
	a, path := writeSession(t, "-p",
		`{"type":"user","uuid":"u1","message":{"content":"go"}}`,
		`{"type":"assistant","uuid":"a1","message":{"content":[{"type":"text","text":"Two things."},{"type":"tool_use","id":"t1","name":"AskUserQuestion","input":{"questions":[{"question":"Both?"},{"question":"Now?"}]}},{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","uuid":"u2","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Your questions have been answered"}]},"toolUseResult":{"answers":{"Now?":"later","Both?":"yes, both"}}}`,
		`{"type":"user","uuid":"u3","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"\"answers\""}]},"toolUseResult":"a string with \"answers\""}`,
	)
	msgs, err := a.Messages(context.Background(), adapter.Session{SourcePath: path})
	if err != nil || len(msgs) != 2 || len(msgs[1].Tools) != 2 {
		t.Fatalf("messages = %+v, %v", msgs, err)
	}
	want := []adapter.Question{{Text: "Both?", Answer: "yes, both"}, {Text: "Now?", Answer: "later"}}
	if got := msgs[1].Tools[0].Questions; !slices.Equal(got, want) {
		t.Errorf("questions = %+v", got)
	}
	if msgs[1].Tools[1].Output != `"answers"` {
		t.Errorf("output = %q", msgs[1].Tools[1].Output)
	}
}

func TestMessagesMarkFailedCalls(t *testing.T) {
	const calls = `{"type":"assistant","uuid":"t1","message":{"role":"assistant","content":[{"type":"tool_use","id":"y","name":"Bash","input":{"command":"go test ./...","description":"Run the tests"}},{"type":"tool_use","id":"z","name":"Edit","input":{"file_path":"/a/b.go","old_string":"x","new_string":"y"}}]}}`
	const results = `{"type":"user","uuid":"r1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"y","is_error":true,"content":"FAIL"},{"type":"tool_result","tool_use_id":"z","content":"updated"}]}}`
	a1 := `{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`
	a, _ := writeSession(t, "p", userPrompt, calls, results, a1)
	msgs := messagesOf(t, a)
	tools := msgs[len(msgs)-1].Tools
	if len(tools) != 2 || !tools[0].Failed || tools[0].Label != "Run the tests" || tools[0].Output != "FAIL" {
		t.Fatalf("tools = %#v", tools)
	}
	if tools[1].Failed || tools[1].Diff != "-x\n+y" {
		t.Errorf("edit = %#v", tools[1])
	}
}

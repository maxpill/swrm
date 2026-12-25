// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func icLine(item string) string {
	return `{"timestamp":"2026-12-15T10:00:00.000Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"` + newID + `","turn_id":"t1","item":` + item + `}}`
}

func icUser(text string) string {
	return icLine(`{"type":"UserMessage","id":"u","content":[{"type":"text","text":` + jsonStr(text) + `,"text_elements":[]}]}`)
}

func icAgent(text string) string {
	return icLine(`{"type":"AgentMessage","id":"a","content":[{"type":"Text","text":` + jsonStr(text) + `}],"phase":"final_answer"}`)
}

func riMessage(role, text string) string {
	part := "input_text"
	if role == "assistant" {
		part = "output_text"
	}
	return `{"timestamp":"2026-12-15T10:00:00.000Z","type":"response_item","payload":{"type":"message","role":"` + role + `","content":[{"type":"` + part + `","text":` + jsonStr(text) + `}]}}`
}

const questionReply = "<send_user_message_question_reply>\n" +
	`[{"answer":"Keep those records for now","question":"May I delete the old rows?","questionItemId":"[\"request_user_input_async\",\"call_1\",0]"}]` +
	"\n</send_user_message_question_reply>"

// currentRollout is the shape Codex 0.17x writes: no user_message or
// agent_message events, item_completed items instead, each message twinned by a
// response_item, and shell commands run through the code-mode exec wrapper.
func currentRollout(id string) []string {
	return []string{
		`{"timestamp":"2026-12-15T10:00:00.000Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w","source":"vscode"}}`,
		`{"timestamp":"2026-12-15T10:00:00.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		`{"timestamp":"2026-12-15T10:00:00.000Z","type":"turn_context","payload":{"model":"gpt-6"}}`,
		riMessage("user", "# AGENTS.md instructions for /w\n\n<INSTRUCTIONS>\nrules\n</INSTRUCTIONS>"),
		riMessage("user", "read the plan and implement it"),
		icUser("read the plan and implement it"),
		`{"timestamp":"2026-12-15T10:00:01.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"e1","name":"exec","input":"const r = await tools.exec_command({cmd:\"cat plan.md\"});"}}`,
		icLine(`{"type":"CommandExecution","id":"exec-1","command":["/bin/zsh","-lc","cat plan.md"],"cwd":"file:///w","aggregated_output":"step 1\nstep 2","status":"completed"}`),
		`{"timestamp":"2026-12-15T10:00:02.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"e1","output":[{"type":"input_text","text":"Script completed"}]}}`,
		icAgent("May I delete the old rows?"),
		riMessage("assistant", "May I delete the old rows?"),
		riMessage("user", questionReply),
		icUser(questionReply),
		icAgent("Kept them. Done."),
		riMessage("assistant", "Kept them. Done."),
		`{"timestamp":"2026-12-15T10:05:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
	}
}

func TestCurrentRolloutReadsItemCompletedEvents(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-12-15T10-00-00-"+newID+".jsonl", currentRollout(newID)...)
	s, ok := listByID(t, home)[newID]
	if !ok {
		t.Fatal("current rollout not listed")
	}
	msgs, err := (&Adapter{Home: home}).Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ speaker, text, anchor string }{
		{"You", "read the plan and implement it", "line:5"},
		{"Codex", "May I delete the old rows?", "line:10"},
		{"You", "Keep those records for now", "line:12"},
		{"Codex", "Kept them. Done.", "line:14"},
	}
	if len(msgs) != len(want) {
		t.Fatalf("got %d messages, want %d: %+v", len(msgs), len(want), msgs)
	}
	for i, w := range want {
		if m := msgs[i]; m.Speaker != w.speaker || m.Text != w.text || m.Anchor != w.anchor {
			t.Errorf("message %d = %s %q @%s, want %s %q @%s", i, m.Speaker, m.Text, m.Anchor, w.speaker, w.text, w.anchor)
		}
	}
	if s.MessageCount != len(msgs) || s.Title != "read the plan and implement it" {
		t.Errorf("count = %d, title = %q", s.MessageCount, s.Title)
	}
	tools := msgs[1].Tools
	if len(tools) != 1 || tools[0].Name != "exec_command" || tools[0].Summary != "cat plan.md" || tools[0].Output != "step 1\nstep 2" {
		t.Errorf("tools = %#v; want the CommandExecution, not its exec wrapper", tools)
	}
	tr, err := (&Adapter{Home: home}).Transcript(context.Background(), s)
	if err != nil || tr != "read the plan and implement it\nMay I delete the old rows?\nKeep those records for now\nKept them. Done.\n" {
		t.Errorf("transcript = %q, err %v", tr, err)
	}
}

// A fork cut at an assistant turn keeps its response_item twin, the record
// Codex rebuilds the model's history from.
func TestForkAtAnItemCompletedTurnKeepsItsTwin(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-12-15T10-00-00-"+newID+".jsonl", currentRollout(newID)...)
	a := &Adapter{Home: home}
	s := listByID(t, home)[newID]
	msgs, err := a.Messages(context.Background(), s)
	if err != nil || len(msgs) < 2 {
		t.Fatalf("msgs = %d, %v", len(msgs), err)
	}
	fork, err := a.Fork(context.Background(), s, msgs[1].Anchor)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := readLines(context.Background(), fork.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	var l rolloutLine
	if json.Unmarshal(lines[len(lines)-1], &l) != nil {
		t.Fatal("last line unreadable")
	}
	if role, text := itemMessage(l); role != "assistant" || text != "May I delete the old rows?" {
		t.Errorf("fork ends with %s %q; want the assistant response_item", role, text)
	}
	got, err := a.Messages(context.Background(), adapter.Session{SourcePath: fork.SourcePath})
	if err != nil || len(got) != 2 {
		t.Errorf("fork messages = %d, %v", len(got), err)
	}
}

// importRollout is a Codex Desktop import of a Claude Code conversation: its
// tool calls and results arrive as assistant messages in marker text.
func importRollout(id string, events bool) []string {
	lines := []string{`{"timestamp":"2026-12-16T13:31:52.042Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w","source":"vscode"}}`}
	add := func(role, text string) {
		if events && role == "user" {
			lines = append(lines, icUser(text))
		} else if events {
			lines = append(lines, icAgent(text))
		}
		lines = append(lines, riMessage(role, text))
	}
	add("user", "give me yesterday's ingest reports")
	add("assistant", "[external_agent_tool_call: Bash]\ndescription: Read the memory\ncommand: cat a.md; ls\n[/external_agent_tool_call]")
	add("assistant", "[external_agent_tool_result]\nmemory body\n[/external_agent_tool_result]")
	add("assistant", "[external_agent_tool_call: Edit]\nfile: /p/a.go\n[/external_agent_tool_call]")
	add("assistant", "[external_agent_tool_result: error]\nExit code 1\n[/external_agent_tool_result]")
	add("assistant", `[external_agent_tool_call: ToolSearch]`+"\n"+`input: {"query":"select:Read","max_results":1}`+"\n[/external_agent_tool_call]")
	add("assistant", "Here are the reports.")
	if events {
		lines = append(lines, icAgent("<EXTERNAL SESSION IMPORTED>"))
	}
	return lines
}

func TestImportMarkersAreToolCalls(t *testing.T) {
	for _, events := range []bool{true, false} {
		home := t.TempDir()
		writeRollout(t, home, "rollout-2026-12-16T14-31-52-"+newID+".jsonl", importRollout(newID, events)...)
		s := listByID(t, home)[newID]
		msgs, err := (&Adapter{Home: home}).Messages(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 2 || msgs[0].Text != "give me yesterday's ingest reports" || msgs[1].Text != "Here are the reports." {
			t.Fatalf("events=%v: messages = %+v", events, msgs)
		}
		if s.MessageCount != len(msgs) {
			t.Errorf("events=%v: MessageCount = %d, Messages = %d", events, s.MessageCount, len(msgs))
		}
		tools := msgs[1].Tools
		if len(tools) != 3 {
			t.Fatalf("events=%v: tools = %#v", events, tools)
		}
		if tools[0].Name != "Bash" || tools[0].Summary != "cat a.md; ls" || tools[0].Output != "memory body" {
			t.Errorf("bash = %#v", tools[0])
		}
		if tools[1].Name != "Edit" || tools[1].Summary != "/p/a.go" || len(tools[1].Files) != 1 || tools[1].Output != "Exit code 1" {
			t.Errorf("edit = %#v", tools[1])
		}
		if tools[2].Name != "ToolSearch" || tools[2].Summary != "select:Read" || tools[2].Output != "" {
			t.Errorf("tool search = %#v", tools[2])
		}
	}
}

// Search indexes every transcript, and a long session's rollout is mostly tool
// output: Transcript reads the file once and decodes none of it.
func TestTranscriptSkipsToolOutput(t *testing.T) {
	big := strings.Repeat("x", 8<<20)
	lines := currentRollout(newID)
	lines = append(lines[:9:9], append([]string{
		`{"timestamp":"2026-12-15T10:00:02.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"e1","output":"` + big + `"}}`,
		icLine(`{"type":"CommandExecution","id":"exec-2","command":["ls"],"aggregated_output":"` + big + `"}`),
	}, lines[9:]...)...)
	home := t.TempDir()
	p := writeRollout(t, home, "rollout-2026-12-15T10-00-00-"+newID+".jsonl", lines...)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	allocated := func(f func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		f()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	read := allocated(func() { _ = adapter.EachLine(context.Background(), p, func(int, []byte) {}) })
	var tr string
	alloc := allocated(func() {
		tr, err = (&Adapter{Home: home}).Transcript(context.Background(), adapter.Session{SourcePath: p})
	})
	if err != nil || tr != "read the plan and implement it\nMay I delete the old rows?\nKeep those records for now\nKept them. Done.\n" {
		t.Fatalf("transcript = %q, err %v", tr, err)
	}
	if alloc > read+uint64(st.Size())/4 {
		t.Errorf("Transcript allocated %d MB where reading the %d MB rollout once takes %d MB; it decoded tool output or read the file twice",
			alloc>>20, st.Size()>>20, read>>20)
	}
}

// Messages reads a rollout once, and the output of a code-mode exec wrapper
// whose commands item_completed already recorded is never decoded.
func TestMessagesReadOnceAndSkipWrapperOutput(t *testing.T) {
	big := strings.Repeat("x", 8<<20)
	lines := currentRollout(newID)
	lines[8] = `{"timestamp":"2026-12-15T10:00:02.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"e1","output":[{"type":"input_text","text":"` + big + `"}]}}`
	p := writeRollout(t, t.TempDir(), "rollout-2026-12-15T10-00-00-"+newID+".jsonl", lines...)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	var before, mid, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_ = adapter.EachLine(context.Background(), p, func(int, []byte) {})
	runtime.ReadMemStats(&mid)
	msgs, err := (&Adapter{}).Messages(context.Background(), adapter.Session{SourcePath: p})
	runtime.ReadMemStats(&after)
	if err != nil || len(msgs) != 4 || len(msgs[1].Tools) != 1 || msgs[1].Tools[0].Output != "step 1\nstep 2" {
		t.Fatalf("messages = %+v, err %v", msgs, err)
	}
	read, alloc := mid.TotalAlloc-before.TotalAlloc, after.TotalAlloc-mid.TotalAlloc
	if alloc > read+uint64(st.Size())/4 {
		t.Errorf("Messages allocated %d MB where reading the %d MB rollout once takes %d MB", alloc>>20, st.Size()>>20, read>>20)
	}
}

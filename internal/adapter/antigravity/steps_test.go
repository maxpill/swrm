// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// stepMeta is the metadata message every step carries at field 5: a step id
// and timestamps, none of it prose.
func stepMeta(extra ...byte) []byte {
	return protoBytes(5, append(append(protoVarint(3, 2), protoString(12, phantomID)...), extra...))
}

// toolCallMsg is a call as agy 1.6 records it: {1: call id, 2: name, 3: JSON args}.
func toolCallMsg(name, args string) []byte {
	return append(append(protoString(1, "call_9359775870404451800"), protoString(2, name)...), protoString(3, args)...)
}

// plannerStep is an assistant step: field 20 holds the reply at 1 (again at
// 8), the reasoning summary at 3 and the calls it announces at 7.
func plannerStep(reply, reasoning string, calls ...[]byte) []byte {
	var resp []byte
	if reply != "" {
		resp = append(resp, protoString(1, reply)...)
	}
	resp = append(resp, protoString(3, reasoning)...)
	resp = append(resp, protoString(6, "lT8la-TrIva9kdUP65iDuAY")...)
	for _, c := range calls {
		resp = append(resp, protoBytes(7, c)...)
	}
	if reply != "" {
		resp = append(resp, protoString(8, reply)...)
	}
	return append(append(protoVarint(1, assistantStepType), stepMeta()...), protoBytes(20, resp)...)
}

// toolStep132 is a tool run: the call at (5,4) and its output at (140,2,1).
func toolStep132(name, args, output string) []byte {
	result := protoBytes(1, append(protoString(1, "Path"), protoString(2, "/work/notes.md")...))
	result = append(result, protoBytes(2, append(protoString(1, output), protoBytes(3, protoString(5, "Analyzed"))...))...)
	return append(append(protoVarint(1, 132), stepMeta(protoBytes(4, toolCallMsg(name, args))...)...), protoBytes(140, result)...)
}

// olderToolStep is a tool run before agy 1.6: a step type per tool, the call
// where 132 keeps it and the result in a field of its own.
func olderToolStep(typ int, name, args string) []byte {
	step := append(protoVarint(1, typ), protoVarint(4, 3)...)
	step = append(step, stepMeta(protoBytes(4, toolCallMsg(name, args))...)...)
	return append(step, protoBytes(typ+5, protoString(1, "what the tool printed, as a sentence"))...)
}

type stepRow struct {
	typ     int
	payload []byte
}

func writeSteps(t *testing.T, home, id string, rows ...stepRow) {
	t.Helper()
	writeConvDB(t, home, id, "placeholder prompt for the fixture")
	db, err := sql.Open("sqlite", filepath.Join(home, "conversations", id+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("delete from steps"); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if _, err := db.Exec("insert into steps values (?, ?, ?)", i, r.typ, r.payload); err != nil {
			t.Fatal(err)
		}
	}
}

// agy 1.6 writes the reasoning summary beside the reply and runs tools as step 132;
// the test checks that both replies and tool runs render.
func TestCurrentAgyStepsRenderRepliesAndTools(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	const id = "cccccccc-0000-1111-2222-333333333333"
	writeSteps(t, a.Home, id,
		stepRow{userStepType, typedPayload("run the tests and fix the notes file")},
		stepRow{15, plannerStep("", "Planning the test run before touching anything else", toolCallMsg("run_command", `{"CommandLine":"go test ./..."}`))},
		stepRow{132, toolStep132("run_command", `{"CommandLine":"go test ./...","Cwd":"/work"}`, "ok  \texample/pkg\t0.2s")},
		stepRow{15, plannerStep("", "The tests pass, so the notes file needs the edit now", toolCallMsg("edit_file", `{"Path":"/work/notes.md"}`))},
		stepRow{132, toolStep132("edit_file", `{"Path":"/work/notes.md","Target":"a","Replacement":"b"}`, "The edit was applied.")},
		stepRow{15, plannerStep("Done: tests pass and the notes are fixed.", "Summarising the result for the user now")},
	)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %#v, %v", sessions, err)
	}
	s := sessions[0]
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || s.MessageCount != len(msgs) || msgs[1].Text != "Done: tests pass and the notes are fixed." {
		t.Fatalf("MessageCount %d, turns %#v", s.MessageCount, msgs)
	}
	tools := msgs[1].Tools
	if len(tools) != 2 || tools[0].Name != "run_command" || tools[0].Summary != "go test ./..." || !strings.Contains(tools[0].Output, "example/pkg") {
		t.Fatalf("tools = %#v", tools)
	}
	if tools[1].Name != "edit_file" || !slices.Equal(tools[1].Files, []string{"/work/notes.md"}) || tools[1].Output != "The edit was applied." {
		t.Errorf("edit = %#v", tools[1])
	}
	transcript, err := a.Transcript(context.Background(), s)
	if err != nil || strings.Contains(transcript, "Planning the test run") || !strings.Contains(transcript, "notes are fixed") {
		t.Errorf("transcript = %q, %v", transcript, err)
	}
}

// A step that failed keeps its reason at (31,2) and has no output.
func TestFailedAgyStepCarriesItsReason(t *testing.T) {
	step := append(append(protoVarint(1, 132), stepMeta(protoBytes(4, toolCallMsg("run_command", `{"CommandLine":"go vet","toolSummary":"Vet the code"}`))...)...),
		protoBytes(31, append(protoVarint(1, 2), protoString(2, "exit status 1")...))...)
	tc, ok := toolStepCall(step)
	if !ok || !tc.Failed || tc.Error != "exit status 1" || tc.Output != "" || tc.Label != "Vet the code" {
		t.Errorf("got %#v", tc)
	}
	if tc, ok := toolStepCall(toolStep132("run_command", `{"CommandLine":"go vet"}`, "ok")); !ok || tc.Failed || tc.Error != "" {
		t.Errorf("a step that ran = %#v", tc)
	}
}

func TestOlderAgyToolStepsAreCalls(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	const id = "dddddddd-0000-1111-2222-333333333333"
	older := func(typ int, name, args string) stepRow {
		return stepRow{typ, olderToolStep(typ, name, args)}
	}
	bare := func(typ int) stepRow {
		return stepRow{typ, append(protoVarint(1, typ), protoBytes(typ+5, protoString(1, "a sentence nobody said in this conversation"))...)}
	}
	writeSteps(t, a.Home, id,
		stepRow{userStepType, typedPayload("tidy the notes")},
		stepRow{15, plannerStep("Looking around first.", "reasoning")},
		older(9, "list_dir", `{"DirectoryPath":"/work"}`),
		older(7, "grep_search", `{"Query":"TODO"}`),
		older(8, "view_file", `{"AbsolutePath":"/work/notes.md"}`),
		older(5, "replace_file_content", `{"TargetFile":"/work/notes.md"}`),
		older(21, "run_command", `{"CommandLine":"go vet"}`),
		older(33, "search_web", `{"query":"agy steps"}`),
		bare(17), bare(23), bare(98), bare(101), bare(139),
		stepRow{15, plannerStep("The notes are tidy.", "reasoning")},
	)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %#v, %v", sessions, err)
	}
	msgs, err := a.Messages(context.Background(), sessions[0])
	if err != nil || len(msgs) != 3 || sessions[0].MessageCount != len(msgs) {
		t.Fatalf("MessageCount %d, turns %#v, %v", sessions[0].MessageCount, msgs, err)
	}
	var got []string
	for _, tc := range msgs[1].Tools {
		got = append(got, tc.Name+" "+tc.Summary)
	}
	want := []string{"list_dir /work", "grep_search TODO", "view_file /work/notes.md", "replace_file_content /work/notes.md", "run_command go vet", "search_web agy steps"}
	if !slices.Equal(got, want) || len(msgs[0].Tools)+len(msgs[2].Tools) != 0 {
		t.Errorf("calls = %q, want %q", got, want)
	}
	if !slices.Equal(msgs[1].Tools[3].Files, []string{"/work/notes.md"}) {
		t.Errorf("edit = %#v", msgs[1].Tools[3])
	}
}

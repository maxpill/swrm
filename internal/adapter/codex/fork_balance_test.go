// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func callLine(typ, id string) []byte {
	return []byte(`{"type":"response_item","payload":{"type":"` + typ + `","call_id":"` + id + `"}}`)
}

func TestCutsToolCallIgnoresCallsOrphanedInTheOriginal(t *testing.T) {
	msg := []byte(`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`)
	records := [][]byte{
		callLine("function_call", "interrupted"), // never answered, even in the original
		msg,
		callLine("function_call", "a"),
		callLine("function_call_output", "a"),
		msg,
		callLine("function_call", "b"),
		callLine("function_call_output", "b"),
	}
	if cutsToolCall(records, 5) {
		t.Error("an old orphan refused the cut")
	}
	// A call whose output the cut removed must still refuse it.
	if !cutsToolCall(records, 6) {
		t.Error("a cut between a call and its output was allowed")
	}
}

func TestReadLinesHandlesHugeLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "r.jsonl")
	huge := `{"x":"` + strings.Repeat("a", 17<<20) + `"}`
	if err := os.WriteFile(p, []byte("{}\n"+huge+"\n{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, err := readLines(context.Background(), p)
	if err != nil || len(lines) != 3 || len(lines[1]) != len(huge) {
		t.Fatalf("got %d lines, err %v", len(lines), err)
	}
}

func TestCutsToolCallSeesACutLocalShellCall(t *testing.T) {
	msg := []byte(`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`)
	records := [][]byte{
		msg,
		callLine("local_shell_call", "s"),
		callLine("function_call_output", "s"),
	}
	if !cutsToolCall(records, 2) {
		t.Error("a cut after an unanswered local_shell_call was allowed")
	}
	if cutsToolCall(records, 3) || cutsToolCall(records, 1) {
		t.Error("a cut outside the call was refused")
	}
}

func TestForkRefusesAnAnchorInsideAToolCall(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-2026-01-02T03-04-05-0198a000-0000-7000-8000-000000000001.jsonl")
	body := `{"type":"session_meta","payload":{"id":"0198a000-0000-7000-8000-000000000001"}}
{"type":"response_item","payload":{"type":"function_call","call_id":"c"}}
{"type":"response_item","payload":{"type":"message","role":"assistant"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"c"}}
`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{Home: home}
	_, err := a.Fork(context.Background(), adapter.Session{ID: "x", SourcePath: p}, "line:2")
	if err == nil || !strings.Contains(err.Error(), "tool call") {
		t.Fatalf("err = %v, want a tool-call refusal", err)
	}
}

// The cut is judged in one pass: dropping a line at a time and re-reading the
// rest took minutes on a long rollout.
func TestForkJudgesALongRolloutsCutQuickly(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-2026-01-02T03-04-05-0198a000-0000-7000-8000-000000000002.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"session_meta","payload":{"id":"0198a000-0000-7000-8000-000000000002"}}` + "\n")
	b.Write(append(callLine("function_call", "c"), '\n'))
	for range 19_998 {
		b.WriteString(`{"type":"response_item","payload":{"type":"message","role":"assistant"}}` + "\n")
	}
	b.Write(append(callLine("function_call_output", "c"), '\n'))
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := (&Adapter{Home: home}).Fork(context.Background(), adapter.Session{ID: "x", SourcePath: p}, "line:19999")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "tool call") {
			t.Fatalf("err = %v, want a tool-call refusal", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Fork took over a second to judge the cut")
	}
}

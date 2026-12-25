// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func writeTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func userLine(uuid, text string) string {
	return `{"type":"user","uuid":"` + uuid + `","cwd":"/tmp/demo","timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"` + text + `"}}`
}

// A transcript line can exceed any fixed buffer, as a pasted image does; reading must go on past it.
func TestTranscriptReadsPastAHugeLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeTranscript(t, path, userLine("a", "before"), userLine("b", strings.Repeat("x", 9<<20)), userLine("c", "after the image"))
	s := adapter.Session{SourcePath: path}
	text, err := (&Adapter{}).Transcript(context.Background(), s)
	if err != nil || !strings.Contains(text, "after the image") {
		t.Fatalf("Transcript err=%v, has tail=%v", err, strings.Contains(text, "after the image"))
	}
	msgs, err := (&Adapter{}).Messages(context.Background(), s)
	if err != nil || len(msgs) != 3 {
		t.Fatalf("Messages = %d turns, %v; want 3", len(msgs), err)
	}
}

// An API error (a quota notice, a dropped stream) is Claude Code's own
// <synthetic> record, not a reply: the prompt it follows is still unanswered.
func TestAPIErrorRecordIsNotAReply(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "api_error.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := writeSession(t, "-tmp-demo", strings.TrimSpace(string(data)))
	s := listOne(t, a)
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Speaker != "You" || s.MessageCount != len(msgs) {
		t.Fatalf("MessageCount %d, turns %#v", s.MessageCount, msgs)
	}
	if len(msgs[0].Tools) != 1 || msgs[0].Tools[0].Output != "--- FAIL: TestLaunch (0.20s)" {
		t.Errorf("tools = %#v", msgs[0].Tools)
	}
	preview, err := a.Preview(context.Background(), s, 10)
	if err != nil || strings.Contains(preview, "hit your session limit") {
		t.Errorf("preview shows the quota notice as a reply: %q, %v", preview, err)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// export, fork and handoff take <cli>/<id>; the lists that find a session have
// to print exactly that, and a recorded cwd or branch must not replay escapes.
func TestSearchAndSessionsPrintTheKeyAndStripEscapes(t *testing.T) {
	h := newHome(t)
	evil := "\x1b]52;c;ZXZpbA==\x07"
	h.write(filepath.Join(".claude", "projects", "projA", "aaaa-1111.jsonl"), joinLines([]string{
		jsonLine(map[string]any{
			"type": "user", "cwd": "/w/proj" + evil, "gitBranch": "main" + evil, "timestamp": "2026-08-01T10:00:00Z",
			"message": map[string]any{"role": "user", "content": "the woodpecker drill needs filters"},
		}),
		jsonLine(map[string]any{
			"type": "assistant", "requestId": "req-a", "timestamp": "2026-08-01T10:00:05Z", "gitBranch": "main" + evil,
			"message": map[string]any{"id": "msg-a", "model": "claude-opus-4", "content": []any{map[string]any{"type": "text", "text": "understood"}}},
		}),
	}))
	for _, args := range [][]string{{"sessions"}, {"search", "woodpecker"}} {
		out := h.mustRun(args...)
		if !strings.Contains(out, "claude/aaaa-1111\t") {
			t.Errorf("%v does not print the cli/id key:\n%q", args, out)
		}
		if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
			t.Errorf("%v printed a control character:\n%q", args, out)
		}
	}
}

// `swrm -` resumes this project's newest session; `--any` widens it to every project.
func TestResumeLastWithNothingHereNamesAny(t *testing.T) {
	h := newHome(t)
	elsewhere := t.TempDir()
	h.seedClaudeIn("projA", "aaaa-1111", elsewhere, "please fix the pricing table")
	h.mustRun("sessions")
	out, errOut, code := h.run("-")
	if code == 0 || strings.Contains(out, "→") || !strings.Contains(errOut, "--any") {
		t.Errorf("swrm - with no session here: exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if out := h.mustRun("-", "--any"); !strings.Contains(out, "aaaa-1111") {
		t.Errorf("swrm - --any did not resume the newest session:\n%s", out)
	}
}

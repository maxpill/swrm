// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --print renders the handoff document without writing a file or launching.
func TestHandoffPrintRendersTheDocument(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "please fix the pricing table")
	h.mustRun("sessions")

	out := h.mustRun("handoff", "claude/aaaa-1111", "--print")
	for _, want := range []string{
		"# Handoff:", "- source: ", "aaaa-1111", "## Original task", "please fix the pricing table",
		`<turn n="1" speaker="You"`, "(the original task above)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("handoff missing %q:\n%s", want, out)
		}
	}
	if same := h.mustRun("handoff", "claude:aaaa-1111", "--print", "--full"); same != out {
		t.Error("cli:id and --full changed a one-turn document")
	}
	if fileExists(h.path(".config/swrm/handoff")) {
		t.Error("--print wrote a handoff file")
	}
}

// --print with a target shows what that target would get, writing nothing.
func TestHandoffPrintShowsWhatTheTargetGets(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "please fix the pricing table")
	h.mustRun("sessions")
	out := h.mustRun("handoff", "claude/aaaa-1111", "--to", "codex", "--print")
	for _, want := range []string{"mode: native", "keeps: 2 of 2 turns verbatim", "── you ──\nHandoff from Claude Code:", "please fix the pricing table", "── assistant ──\nunderstood"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview missing %q:\n%s", want, out)
		}
	}
	if out := h.mustRun("handoff", "claude/aaaa-1111", "--to", "antigravity", "--print"); !strings.Contains(out, "mode: prompt (Antigravity sessions cannot be written by swrm)") {
		t.Errorf("antigravity preview:\n%s", out)
	}
	if fileExists(h.path(".config/swrm/handoff")) || fileExists(h.path(".codex/sessions")) {
		t.Error("--print wrote something")
	}
}

// --dry-run says what would run and writes nothing: no codex session, not
// even one removed again, and no transcript file.
func TestHandoffDryRunWritesNothing(t *testing.T) {
	h := newHome(t)
	proj := h.path("work", "projA")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	h.seedClaudeIn("projA", "aaaa-1111", proj, "please fix the pricing table")
	h.mustRun("sessions")
	out := h.mustRun("handoff", "claude/aaaa-1111", "--to", "codex", "--dry-run", "--note", "go on")
	if !strings.Contains(out, "mode: native") || !strings.Contains(out, `"resume"`) || !strings.Contains(out, `"go on"`) {
		t.Fatalf("dry run:\n%s", out)
	}
	if out := h.mustRun("handoff", "claude/aaaa-1111", "--to", "antigravity", "--dry-run"); !strings.Contains(out, "mode: prompt") || !strings.Contains(out, "Handoff from") {
		t.Errorf("prompt dry run:\n%s", out)
	}
	if fileExists(h.path(".codex", "sessions")) || fileExists(h.path(".config", "swrm", "handoff")) {
		t.Error("the dry run wrote a session or a transcript")
	}
	if _, errOut, code := h.run("handoff", "claude/aaaa-1111", "--to", "antigravity", "--mode", "native", "--dry-run"); code == 0 || !strings.Contains(errOut, "cannot be written") {
		t.Errorf("--mode native to a prompt-only CLI: exit %d, %s", code, errOut)
	}
}

func TestHandoffRejectsBadArguments(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")
	h.mustRun("sessions")
	for _, args := range [][]string{
		{"handoff"},
		{"handoff", "claude/aaaa-1111"},
		{"handoff", "claude/nope-nope", "--to", "codex", "--print"},
		{"handoff", "claude/aaaa-1111", "--to", "nosuchcli", "--print=x"},
		{"handoff", "claude/aaaa-1111", "--to", "codex", "--mode", "fast"},
		{"handoff", "claude/aaaa-1111", "--to", "codex", "--note"},
	} {
		if _, _, code := h.run(args...); code == 0 {
			t.Errorf("%v exited 0", args)
		}
	}
}

// A target that is not installed fails before anything is written.
func TestHandoffToAnUninstalledTargetWritesNothing(t *testing.T) {
	h := newHome(t)
	only := t.TempDir()
	if err := os.Symlink(filepath.Join(h.binDir, "claude"), filepath.Join(only, "claude")); err != nil {
		t.Fatal(err)
	}
	h.binDir = only
	proj := h.path("work", "projA")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	h.seedClaudeIn("projA", "aaaa-1111", proj, "please fix the pricing table")
	h.mustRun("sessions")
	_, errOut, code := h.run("handoff", "claude/aaaa-1111", "--to", "codex", "--dry-run")
	if code == 0 || !strings.Contains(errOut, "not installed") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if fileExists(h.path(".config/swrm/handoff")) || fileExists(h.path(".codex/sessions")) {
		t.Error("something was written before the install check")
	}
	if out := h.mustRun("handoff", "claude/aaaa-1111", "--to", "codex", "--print"); !strings.Contains(out, "mode:") {
		t.Errorf("--print must still preview:\n%s", out)
	}
}

// Transcript text can carry terminal escapes; --print must not replay them.
func TestHandoffPrintStripsTerminalEscapes(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "fix it \x1b]52;c;ZXZpbA==\x07 and \x1b[31mred\x1b[0m\nsecond line\tindented")
	h.mustRun("sessions")
	for _, args := range [][]string{
		{"handoff", "claude/aaaa-1111", "--print"},
		{"handoff", "claude/aaaa-1111", "--to", "codex", "--print"},
	} {
		out := h.mustRun(args...)
		if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
			t.Errorf("%v printed a control character:\n%q", args, out)
		}
		if !strings.Contains(out, "second line\tindented") {
			t.Errorf("%v lost the newline or tab:\n%q", args, out)
		}
	}
}

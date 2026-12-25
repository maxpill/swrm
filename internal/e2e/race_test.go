// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// in runs name in dir with the fixture's environment and a terminal swrm
// cannot open tabs in.
func (h *Home) in(dir, stdin, name string, args ...string) (string, error) {
	h.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(h.env(), "TERM_PROGRAM=none", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func TestRaceFromStartToBlame(t *testing.T) {
	h := newHome(t)
	bin, err := swrmBinary()
	if err != nil {
		t.Fatal(err)
	}
	repo := h.path("work")
	must := func(name string, args ...string) string {
		t.Helper()
		out, err := h.in(repo, "", name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	refused := func(want string, args ...string) {
		t.Helper()
		if out, err := h.in(repo, "", bin, args...); err == nil || !strings.Contains(out, want) {
			t.Errorf("%v: %v\n%s\nwant a refusal with %q", args, err, out, want)
		}
	}
	h.write("work/a.txt", "one\n")
	must("git", "init", "-q", "-b", "main")
	must("git", "add", ".")
	must("git", "commit", "-qm", "first")

	refused("at least two agents", "race", "add a line", "claude")
	out := must(bin, "race", "add a 'second' line", "claude", "codex", "--test", "test -f new.txt")
	tree := h.path(".config", "swrm", "race", "add-a-second", "claude")
	if real, err := filepath.EvalSymlinks(tree); err == nil {
		tree = real
	}
	if want := "cd '" + tree + "' && swrm claude@standard '--' 'add a '\\''second'\\'' line'"; !strings.Contains(out, want) {
		t.Fatalf("no command to start claude by hand (%s):\n%s", want, out)
	}

	if err := os.WriteFile(filepath.Join(tree, "new.txt"), []byte("written by the racer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.write(".claude/projects/race/r1.jsonl", joinLines([]string{
		jsonLine(map[string]any{"type": "user", "cwd": tree, "timestamp": "2026-08-01T10:00:00Z",
			"message": map[string]any{"role": "user", "content": "add a second line"}}),
		jsonLine(map[string]any{"type": "assistant", "timestamp": "2026-08-01T10:00:05Z", "message": map[string]any{"id": "m", "model": "claude-opus-4",
			"content": []any{map[string]any{"type": "tool_use", "id": "t", "name": "Write",
				"input": map[string]any{"file_path": filepath.Join(tree, "new.txt"), "content": "written by the racer\n"}}}}}),
		jsonLine(map[string]any{"type": "assistant", "timestamp": "2026-08-01T10:00:06Z", "message": map[string]any{"id": "m2", "model": "claude-opus-4",
			"content": []any{map[string]any{"type": "text", "text": "done"}}}}),
	}))
	out = must(bin, "race", "show", "add-a-second", "--test")
	for _, want := range []string{"1 file +1 −0", "tests pass", "tests fail", "not started", "closed"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	refused("not merged anywhere: claude", "race", "clean", "add-a-second")
	refused("changed nothing", "race", "pick", "add-a-second", "codex")
	must(bin, "race", "pick", "add-a-second", "claude")
	if got := must("git", "status", "--porcelain"); got != "A  new.txt\n" {
		t.Errorf("after pick: %q", got)
	}
	if out, err := h.in(repo, "n\n", bin, "race", "clean", "add-a-second"); err != nil || !strings.Contains(out, "cancelled") || !fileExists(tree) {
		t.Errorf("a refused question: %v\n%s", err, out)
	}
	if out, err := h.in(repo, "y\n", bin, "race", "clean", "add-a-second"); err != nil || fileExists(tree) {
		t.Errorf("clean: %v\n%s", err, out)
	}
	if out := must("git", "branch", "--list", "race/*"); out != "" {
		t.Errorf("branches left: %s", out)
	}
	must("git", "commit", "-qm", "picked")
	if out := must(bin, "blame", "new.txt:1"); !strings.Contains(out, "claude/r1") || !strings.Contains(out, "exact") {
		t.Errorf("blame = %s", out)
	}
	if out := must(bin, "live"); !strings.Contains(out, "no running sessions") {
		t.Errorf("live = %s", out)
	}
}

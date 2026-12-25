// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"bufio"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

func TestAskRunsATaskInEachCLI(t *testing.T) {
	h := newHome(t)
	for target, want := range map[string]string{
		"claude":      "claude fake-session-1 read: look\n",
		"codex":       "codex fake-thread-1 read-only: look\n",
		"antigravity": "agy fake-conv-1 plan: look\n",
	} {
		out, errOut, code := h.run("ask", target, "look")
		if code != 0 || out != want {
			t.Errorf("%s: %d %q\n%s", target, code, out, errOut)
		}
		if !strings.Contains(errOut, "continue with: swrm ask --continue "+target+"/fake-") {
			t.Errorf("%s: no way to continue in %q", target, errOut)
		}
	}
	if out := h.mustRun("ask", "codex", "fix", "--write"); !strings.Contains(out, "workspace-write") {
		t.Errorf("%q", out)
	}
	if _, errOut, code := h.run("ask", "opencode", "look"); code == 0 || !strings.Contains(errOut, "cannot take a task") {
		t.Errorf("%d %q", code, errOut)
	}
}

func TestAskContinuesAConversationInItsFolder(t *testing.T) {
	h := newHome(t)
	const id = "11111111-2222-3333-4444-555555555555"
	h.seedClaudeIn("proj", id, h.path(), "first question")
	if out := h.mustRun("ask", "--continue", "claude/"+id, "and then"); out != "claude "+id+" read: and then\n" {
		t.Errorf("%q", out)
	}
}

func TestA2AServeAnswersAsk(t *testing.T) {
	h := newHome(t)
	bin, err := swrmBinary()
	if err != nil {
		t.Fatal(err)
	}
	srv := exec.Command(bin, "a2a", "serve", "codex", "--dir", h.Root, "--port", "0")
	srv.Env = h.env()
	logs, err := srv.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Process.Kill() }()
	r := bufio.NewReader(logs)
	first, _ := r.ReadString('\n')
	url := regexp.MustCompile(`http://127\.0\.0\.1:\d+`).FindString(first)
	if url == "" {
		t.Fatalf("no address in %q", first)
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for {
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
		}
	}()

	out, errOut, code := h.run("ask", url, "look")
	if code != 0 || out != "codex fake-thread-1 read-only: look\n" {
		t.Fatalf("%d %q\n%s", code, out, errOut)
	}
	ctx := regexp.MustCompile(`--context (\S+)`).FindStringSubmatch(errOut)
	if ctx == nil {
		t.Fatalf("no context in %q", errOut)
	}
	if out := h.mustRun("ask", url, "more", "--context", ctx[1]); !strings.HasSuffix(out, ": more\n") {
		t.Errorf("%q", out)
	}
	_ = srv.Process.Signal(syscall.SIGTERM)
	<-drained
	if err := srv.Wait(); err != nil {
		t.Errorf("a stopped server: %v", err)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/process"
)

type headlessCLI struct {
	*memCLI
	script string
}

func (h headlessCLI) HeadlessCommand(cwd string) (process.Spec, error) {
	return process.Spec{Cmd: h.script, Dir: cwd}, nil
}

func longConversation() []adapter.Message {
	msgs := []adapter.Message{you("build the parser")}
	for i := range 40 {
		msgs = append(msgs, you(fmt.Sprintf("request %d", i)), bot(strings.Repeat("y", 4000)))
	}
	return msgs
}

func TestSummarizeFeedsTheEarlierTurnsOnStdinInTheTargetEnv(t *testing.T) {
	writeVariants(t, `
[[variant]]
  cli = "hosum"
  name = "x"
  env = ["WHO=preset"]
`)
	dir := t.TempDir()
	seen := filepath.Join(dir, "stdin")
	script := filepath.Join(dir, "fake")
	_ = os.WriteFile(script, []byte("#!/bin/sh\ncat > "+seen+"\necho \"summary from $WHO in $(pwd)\"\n"), 0o700)
	register(t, headlessCLI{newMem("hosum"), script})

	req := request(t, "hosum")
	req.Msgs = longConversation()
	req.Target = Target{CLI: "hosum", Variant: "x", Env: []string{"WHO=preset"}}
	got, err := Summarize(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if real, _ := filepath.EvalSymlinks(req.Session.Cwd); got != "summary from preset in "+real {
		t.Errorf("summary = %q", got)
	}
	in, _ := os.ReadFile(seen)
	if !strings.HasPrefix(string(in), "Summarize the earlier part") || !strings.Contains(string(in), "request 0") || strings.Contains(string(in), "request 39") {
		t.Errorf("stdin must carry the prompt and only the omitted turns:\n%.300s", in)
	}

	req.Msgs = conversation()
	if _, err := Summarize(context.Background(), req); err == nil {
		t.Error("summarized a conversation that is carried whole")
	}
}

// A child the target leaves holding stdout must not keep the summary waiting.
func TestSummarizeReturnsWhileAChildHoldsThePipe(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	script := filepath.Join(t.TempDir(), "fake")
	_ = os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\necho summary\nsleep 8 &\n"), 0o700)
	register(t, headlessCLI{newMem("hohold"), script})
	req := request(t, "hohold")
	req.Msgs = longConversation()
	start := time.Now()
	if got, err := Summarize(context.Background(), req); err != nil || got != "summary" {
		t.Fatalf("summary = %q, %v", got, err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("Summarize returned after %v", d)
	}
}

type blockGuard struct{}

func (blockGuard) AppliesTo(string) bool { return true }
func (blockGuard) Check(context.Context, []string) guard.Result {
	return guard.Result{Level: guard.Block, Message: "plan at 100%"}
}

func TestSummarizeStopsBeforeRunningWhenTheGuardBlocks(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	script := filepath.Join(dir, "fake")
	_ = os.WriteFile(script, []byte("#!/bin/sh\ntouch "+ran+"\necho summary\n"), 0o700)
	register(t, headlessCLI{newMem("hoblock"), script})
	guard.Reset()
	guard.Register(blockGuard{})
	t.Cleanup(guard.Reset)

	req := request(t, "hoblock")
	req.Msgs = longConversation()
	if _, err := Summarize(context.Background(), req); err == nil || !strings.Contains(err.Error(), "plan at 100%") {
		t.Fatalf("err = %v, want the guard's message", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the headless CLI ran although the guard blocked")
	}
}

// An oversized newest omitted turn is still summarized rather than leaving an empty summary.
func TestSummarizeKeepsAnOversizedNewestOmittedTurn(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "stdin")
	script := filepath.Join(dir, "fake")
	_ = os.WriteFile(script, []byte("#!/bin/sh\ncat > "+seen+"\necho summary\n"), 0o700)
	register(t, headlessCLI{newMem("hobig"), script})

	req := request(t, "hobig")
	req.Msgs = []adapter.Message{
		you("build the parser"), bot("ok"), you("read this log"), bot("LOGSTART" + strings.Repeat("L", 400_000)),
		you("now fix it"), bot(strings.Repeat("y", Budget-400)), you("last"), bot("done"),
	}
	if _, err := Summarize(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	in, _ := os.ReadFile(seen)
	doc := string(in)
	for _, want := range []string{"build the parser", "LOGSTART"} {
		if !strings.Contains(doc, want) {
			t.Errorf("the document to summarize lacks %q", want)
		}
	}
	if n := len([]rune(doc)); n > summarizeBudget+len(summaryPrompt)+2000 {
		t.Errorf("the document is %d runes for a budget of %d", n, summarizeBudget)
	}
}

func TestNewestNeverComesBackEmpty(t *testing.T) {
	huge := strings.Repeat("L", 400_000)
	got := newest([]adapter.Message{you("task"), bot("a"), bot(huge)}, summarizeBudget)
	if len(got) != 2 || got[0].Text != "task" || !strings.HasPrefix(got[1].Text, "LLL") || cost(got[1], nil) > summarizeBudget {
		t.Fatalf("got %d messages", len(got))
	}
	m := you("task")
	m.Tools = []adapter.ToolCall{{Name: "Bash", Output: huge}}
	if got := newest([]adapter.Message{m, bot(huge)}, summarizeBudget); len(got) != 2 || got[1].Text == "" {
		t.Fatalf("a task heavy with tool output left %d messages", len(got))
	}
	if got := newest([]adapter.Message{you(huge)}, summarizeBudget); len(got) != 1 || len([]rune(got[0].Text)) > lastRequestRunes+1 {
		t.Fatal("a lone oversized task was not cut")
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package delegate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/cursor"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}

const answer = `echo '{"type":"system","session_id":"s1"}'; echo '{"type":"result","subtype":"success","session_id":"s1","result":"hello"}'`

// fakeClaude puts a claude that runs script on PATH and returns a task for it.
func fakeClaude(t *testing.T, script string) Task {
	t.Helper()
	adapter.Reset([]adapter.Adapter{claude.New(), cursor.New()})
	t.Cleanup(func() { adapter.Reset(nil) })
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return Task{CLI: "claude", Dir: t.TempDir(), Prompt: "do it"}
}

func quiet(string)                 {}
func noEvent(adapter.TaskEvent)    {}
func alive(pid int) bool           { return syscall.Kill(pid, 0) == nil }
func has(err error, s string) bool { return err != nil && strings.Contains(err.Error(), s) }

func TestRunPassesThePromptOnStdinAndReturnsTheAnswer(t *testing.T) {
	task := fakeClaude(t, `cat > stdin; echo "$@" > argv; echo $SWRM_ASK_DEPTH > depth; `+answer)
	res, err := Run(t.Context(), task, quiet, noEvent)
	if err != nil || res.Text != "hello" || res.SessionID != "s1" || res.CLI != "claude" {
		t.Fatalf("%+v %v", res, err)
	}
	for name, want := range map[string]string{"stdin": "do it", "depth": "1\n"} {
		if got, _ := os.ReadFile(filepath.Join(task.Dir, name)); string(got) != want {
			t.Errorf("%s = %q", name, got)
		}
	}
	if argv, _ := os.ReadFile(filepath.Join(task.Dir, "argv")); strings.Contains(string(argv), "do it") {
		t.Errorf("the prompt is in argv: %s", argv)
	}
	task.SessionID, task.Variant = res.SessionID, res.Variant
	if _, err := Run(t.Context(), task, quiet, noEvent); err != nil {
		t.Fatal(err)
	}
	if argv, _ := os.ReadFile(filepath.Join(task.Dir, "argv")); !strings.Contains(string(argv), "--resume s1") {
		t.Errorf("the next turn does not resume: %s", argv)
	}
}

func TestRunReportsATurnThatDidNotEndWell(t *testing.T) {
	for name, tc := range map[string]struct{ script, want string }{
		"cut off":   {`echo '{"type":"system","session_id":"s1"}'; echo '{"type":"resu'`, "stopped before it finished"},
		"silent":    {`exit 0`, "stopped before it finished"},
		"crash":     {`echo boom >&2; exit 3`, "boom"},
		"error":     {`echo '{"type":"result","subtype":"success","is_error":true,"result":"limit reached"}'; exit 1`, "limit reached"},
		"no answer": {`echo '{"type":"result","subtype":"success","result":""}'`, "without an answer"},
	} {
		if _, err := Run(t.Context(), fakeClaude(t, tc.script), quiet, noEvent); !has(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunReadsALineOfAnyLength(t *testing.T) {
	task := fakeClaude(t, `printf '{"type":"user","x":"'; head -c 9000000 /dev/zero | tr '\0' a; echo '"}'; `+answer)
	if res, err := Run(t.Context(), task, quiet, noEvent); err != nil || res.Text != "hello" {
		t.Fatalf("%q %v", res.Text, err)
	}
}

func TestStoppingATaskKillsWhatItStarted(t *testing.T) {
	task := fakeClaude(t, `(trap '' TERM; echo $$ > /dev/null; sleep 60) & echo $! > child; echo '{"type":"system","session_id":"s1"}'; wait`)
	task.Timeout = 700 * time.Millisecond
	start := time.Now()
	res, err := Run(t.Context(), task, quiet, noEvent)
	if !has(err, "did not finish within 700ms") || res.SessionID != "s1" {
		t.Fatalf("%+v %v", res, err)
	}
	if d := time.Since(start); d > stopGrace+3*time.Second {
		t.Errorf("took %s", d)
	}
	data, _ := os.ReadFile(filepath.Join(task.Dir, "child"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; alive(pid); i++ {
		if i == 40 {
			t.Fatal("a child outlived its task")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestACancelledTaskSaysSo(t *testing.T) {
	task := fakeClaude(t, `echo '{"type":"system","session_id":"s1"}'; exec sleep 60`)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	if _, err := Run(ctx, task, quiet, noEvent); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAnAnswerIsKeptWhenAGrandchildHoldsTheOutput(t *testing.T) {
	task := fakeClaude(t, `sleep 30 & `+answer)
	if res, err := Run(t.Context(), task, quiet, noEvent); err != nil || res.Text != "hello" {
		t.Fatalf("%q %v", res.Text, err)
	}
}

func TestRunRefusesBeforeItStarts(t *testing.T) {
	task := fakeClaude(t, "touch ran; "+answer)
	bad := task
	bad.Prompt = " \n"
	if _, err := Run(t.Context(), bad, quiet, noEvent); !has(err, "empty") {
		t.Error(err)
	}
	bad = task
	bad.CLI = "cursor"
	if _, err := Run(t.Context(), bad, quiet, noEvent); !errors.Is(err, adapter.ErrNotSupported) {
		t.Error(err)
	}
	bad = task
	bad.Dir = filepath.Join(task.Dir, "gone")
	if _, err := Run(t.Context(), bad, quiet, noEvent); !has(err, "not a folder") {
		t.Error(err)
	}

	guard.Register(blocker{})
	_, err := Run(t.Context(), task, quiet, noEvent)
	guard.Reset()
	if !has(err, "plan is used up") {
		t.Error(err)
	}

	t.Setenv(DepthEnv, "2")
	if _, err := Run(t.Context(), task, quiet, noEvent); !has(err, "tasks deep") {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(task.Dir, "ran")); err == nil {
		t.Error("a refused task ran")
	}
}

type blocker struct{}

func (blocker) AppliesTo(string) bool { return true }
func (blocker) Check(context.Context, []string) guard.Result {
	return guard.Result{Level: guard.Block, Message: "the plan is used up"}
}

func TestOneWritingTaskPerFolder(t *testing.T) {
	task := fakeClaude(t, answer)
	task.Access = adapter.Write
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(task.Dir, link); err != nil {
		t.Fatal(err)
	}
	release, err := LockDir(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(t.Context(), task, quiet, noEvent); !has(err, "another writing task") {
		t.Errorf("two writers in one folder: %v", err)
	}
	reader := task
	reader.Access = adapter.ReadOnly
	if _, err := Run(t.Context(), reader, quiet, noEvent); err != nil {
		t.Errorf("a reader was held up: %v", err)
	}
	round := task
	round.Access = adapter.Full
	if _, err := Run(t.Context(), round, quiet, noEvent); err != nil {
		t.Errorf("a round was held up by the lock of its own loop: %v", err)
	}
	release()
	if _, err := Run(t.Context(), task, quiet, noEvent); err != nil {
		t.Error(err)
	}
}

func TestARoundLeavesNoProcessBehind(t *testing.T) {
	task := fakeClaude(t, `sleep 60 >/dev/null 2>&1 & echo $! > child; `+answer)
	task.Access = adapter.Full
	if _, err := Run(t.Context(), task, quiet, noEvent); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(task.Dir, "child"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; alive(pid); i++ {
		if i == 40 {
			t.Fatal("a child outlived its round")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

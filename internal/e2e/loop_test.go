// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// loopState is the part of `swrm loop show --json` the tests read.
type loopState struct {
	Running bool `json:"running"`
	Status  struct {
		PID    int `json:"pid"`
		Agents []struct {
			State string `json:"state"`
		} `json:"agents"`
	} `json:"status"`
	Agents []struct {
		Name string `json:"name"`
		Dir  string `json:"dir"`
		Now  struct {
			OK     int `json:"ok"`
			Failed int `json:"failed"`
		} `json:"now"`
		Rounds []struct {
			Answer string `json:"answer"`
		} `json:"rounds"`
	} `json:"agents"`
}

// newLoopHome is a home whose loops end with the test and notify nobody.
func newLoopHome(t *testing.T) (h *Home, bin string) {
	t.Helper()
	h = newHome(t)
	bin, err := swrmBinary()
	if err != nil {
		t.Fatal(err)
	}
	h.write(".config/swrm/ui.json", `{"notifyOff":true}`)
	t.Cleanup(func() {
		dirs, _ := filepath.Glob(h.path(".config", "swrm", "state", "loop", "*"))
		for _, d := range dirs {
			_, _, _ = h.run("loop", "stop", filepath.Base(d))
		}
	})
	return h, bin
}

func (h *Home) loopState(id string) loopState {
	h.t.Helper()
	var s loopState
	if err := json.Unmarshal([]byte(h.mustRun("loop", "show", id, "--json")), &s); err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *Home) waitLoop(id, what string, ok func(loopState) bool) loopState {
	h.t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for {
		s := h.loopState(id)
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(h.path(".config", "swrm", "state", "loop", id, "log"))
			h.t.Fatalf("loop %s: not %s in time: %+v\n%s", id, what, s, log)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func TestALoopOutlivesTheCommandThatStartedIt(t *testing.T) {
	t.Parallel()
	h, bin := newLoopHome(t)
	repo := h.path("work")
	must := func(name string, args ...string) string {
		t.Helper()
		out, err := h.in(repo, "", name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	h.write("work/a.txt", "one\n")
	must("git", "init", "-q", "-b", "main")
	must("git", "add", ".")
	must("git", "commit", "-qm", "first")

	out := must(bin, "loop", "add a line", "claude=2", "codex", "opencode", "--rounds", "2", "--no-awake")
	if !strings.Contains(out, "loop add-a-line runs in the background · claude, claude-2, codex, opencode · 2 rounds each") {
		t.Fatalf("start = %s", out)
	}
	h.waitLoop("add-a-line", "in its first pause", func(s loopState) bool {
		return len(s.Agents) == 4 && s.Agents[0].Now.OK == 1
	})
	if out, err := h.in(repo, "y\n", bin, "race", "clean", "add-a-line"); err == nil || !strings.Contains(out, "loop") {
		t.Errorf("clean took the folders of a running loop: %v\n%s", err, out)
	}
	s := h.waitLoop("add-a-line", "over", func(s loopState) bool { return !s.Running })
	dirs := map[string]bool{}
	for _, a := range s.Agents {
		dirs[a.Dir] = true
		if a.Now.OK != 2 || a.Now.Failed != 0 || len(a.Rounds) != 2 {
			t.Fatalf("%s: %+v", a.Name, a)
		}
		if answer := a.Rounds[1].Answer; !strings.Contains(answer, " full: add a line") || !strings.Contains(answer, "This is round 2 of agent") {
			t.Errorf("%s, round 2: %q", a.Name, answer)
		}
	}
	if len(dirs) != 4 || dirs[repo] {
		t.Errorf("the agents share folders: %v", dirs)
	}
	if out := must(bin, "loop", "list"); !strings.Contains(out, "add-a-line") || !strings.Contains(out, "ended") || !strings.Contains(out, "8 rounds") {
		t.Errorf("list = %s", out)
	}
	if out, err := h.in(repo, "y\n", bin, "race", "clean", "add-a-line"); err != nil {
		t.Errorf("clean after the loop: %v\n%s", err, out)
	}
	if out, err := h.in(repo, "", bin, "loop", "resume", "add-a-line"); err == nil || !strings.Contains(out, "no folder to work in") {
		t.Errorf("resume without its folders: %v\n%s", err, out)
	}
}

func TestStoppingALoopLeavesNoProcess(t *testing.T) {
	t.Parallel()
	h, bin := newLoopHome(t)
	h.write("work/a.txt", "one\n")
	repo := h.path("work")
	pidFile := filepath.Join(repo, "sleep.pid")
	child := func() int {
		data, _ := os.ReadFile(pidFile)
		pid, _ := strconv.Atoi(string(data))
		return pid
	}
	if out, err := h.in(repo, "sleep on it\n", bin, "loop", "-", "claude", "--here", "--until", "8h", "--no-awake"); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	const id = "sleep-on-it"
	s := h.waitLoop(id, "asleep", func(loopState) bool { return child() > 0 })
	if out, err := h.in(repo, "", bin, "loop", "again", "codex", "--here"); err == nil || !strings.Contains(out, "another writing task or loop") {
		t.Errorf("two loops in one folder: %v\n%s", err, out)
	}
	if out, err := h.in(repo, "", "/bin/sh", "-c", "SWRM_ASK_DEPTH=1 '"+bin+"' loop again codex"); err == nil || !strings.Contains(out, "not by an agent") {
		t.Errorf("an agent started a loop: %v\n%s", err, out)
	}
	h.mustRun("loop", "stop", id)
	if !gone(child()) || !gone(s.Status.PID) {
		t.Errorf("still there: round %v, loop %v", !gone(child()), !gone(s.Status.PID))
	}
	if s := h.loopState(id); s.Running || s.Agents[0].Now.Failed != 0 {
		t.Errorf("after the stop: %+v", s)
	}

	if err := os.Remove(pidFile); err != nil {
		t.Fatal(err)
	}
	h.mustRun("loop", "resume", id)
	s = h.waitLoop(id, "asleep again", func(loopState) bool { return child() > 0 })
	// A crash ends the loop but not what it recorded.
	if err := syscall.Kill(s.Status.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	h.waitLoop(id, "seen as gone", func(s loopState) bool { return !s.Running })
	if out := h.mustRun("loop", "show", id); !strings.Contains(out, "cut off") || !strings.Contains(out, "swrm loop resume "+id) {
		t.Errorf("show after a crash = %s", out)
	}
	_ = syscall.Kill(child(), syscall.SIGKILL)
}

func TestTUIRunsALoop(t *testing.T) {
	h, _ := newLoopHome(t)
	h.write(".claude/fake-login", "ana@home.example")
	h.write("work/a.txt", "one\n")
	repo := h.path("work")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-qm", "first"}} {
		if out, err := h.in(repo, "", "git", args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// The conversation the fake claude says it writes.
	h.seedClaudeIn("work", "fake-session-1", repo, "count the sheep")

	tm := startTUI(t, h)
	tm.waitFor("count the sheep", 15*time.Second)
	tm.press("5", "no loops yet", 15*time.Second)
	tm.press("n", "nobody works yet", 20*time.Second)
	if !strings.Contains(tm.screen(), "~/work") {
		t.Fatalf("the project of the last conversation is not the one to work in:\n%s", tm.screen())
	}
	const down = "\x1b[B"
	tm.send("sleep well\r5 q")
	tm.waitFor("5 q", 5*time.Second)
	tm.send(down + down + "1")
	tm.press(down+"1", "a worktree each, until you stop it", 5*time.Second)
	const id = "sleep-well-5"
	tm.press("\x13", id+" runs in the background", 30*time.Second)
	tm.waitFor("read    a.go", 15*time.Second)
	tm.send("q")
	select {
	case <-tm.done:
	case <-time.After(15 * time.Second):
		t.Fatal("swrm did not exit on q")
	}
	if s := h.loopState(id); !s.Running {
		t.Fatal("the loop ended with the screen that started it")
	}

	tm = startTUI(t, h)
	tm.waitFor("loop ●", 15*time.Second)
	tm.press("5", "read    a.go", 15*time.Second)
	// A new prompt waits for the next round, and stopping one agent leaves the other.
	tm.press("e", "change "+id, 20*time.Second)
	tm.send("\x15\x7f\x15say hi")
	tm.press("\x13", "changed; a new prompt counts from the next round", 20*time.Second)
	tm.press("x", "stop what?", 10*time.Second)
	tm.send("y")
	tm.waitFor("claude stopped", 20*time.Second)
	if s := h.loopState(id); s.Status.Agents[0].State != "ended" || s.Status.Agents[1].State != "working" {
		t.Fatalf("after one agent was stopped: %+v", s.Status)
	}
	tm.send("r")
	tm.waitFor("full: say hi", 30*time.Second)

	tm.press("\r", "✓ 2", 10*time.Second)
	tm.press("v", "count the sheep", 20*time.Second)
	tm.press("\x1b", "✓ 2", 10*time.Second)
	tm.send("\x1b")

	pidFile, _ := os.ReadFile(h.path(".config", "swrm", "race", id, "codex", "sleep.pid"))
	child, _ := strconv.Atoi(string(pidFile))
	pid := h.loopState(id).Status.PID
	tm.press("x", "stop what?", 10*time.Second)
	tm.send("l")
	tm.waitFor(id+" stopped", 20*time.Second)
	if child == 0 || !gone(child) || !gone(pid) {
		t.Errorf("still there: round %d %v, loop %d %v", child, !gone(child), pid, !gone(pid))
	}
	tm.press("d", "delete "+id+"?", 20*time.Second)
	tm.send("y")
	tm.waitFor("no loops yet", 20*time.Second)
	left, _ := filepath.Glob(h.path(".config", "swrm", "race", "*"))
	if out, err := h.in(repo, "", "git", "branch", "--list", "race/*"); err != nil || out != "" || len(left) > 0 {
		t.Errorf("left behind: folders %v, branches %q (%v)", left, out, err)
	}
	if out := h.mustRun("loop", "list"); strings.Contains(out, id) {
		t.Errorf("list = %s", out)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const servers = ".config/swrm/store/mcp/servers.toml"

// launches is every command that starts a CLI, each in a home that can.
func launches(t *testing.T, h *Home) map[string]func() (stdout, stderr string, code int) {
	t.Helper()
	proj := h.path("work")
	h.write("work/a.txt", "one\n")
	h.seedClaudeIn("work", "11111111-2222-3333-4444-555555555555", h.path(), "please fix the pricing table")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "one"}} {
		if out, err := h.in(proj, "", "git", args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run := func(args ...string) func() (string, string, int) {
		return func() (string, string, int) { return h.run(args...) }
	}
	return map[string]func() (string, string, int){
		"direct":  run("claude"),
		"resume":  run("-"),
		"handoff": run("handoff", "claude/11111111-2222-3333-4444-555555555555", "--to", "codex"),
		"ask":     run("ask", "codex", "look"),
		"race": func() (string, string, int) {
			bin, err := swrmBinary()
			if err != nil {
				t.Fatal(err)
			}
			out, err := h.in(proj, "", bin, "race", "do it", "claude", "codex")
			if err != nil {
				return "", out, 1
			}
			return "", out, 0
		},
	}
}

// A store edit reaches every CLI before the next one starts, whichever
// command starts it, and a launch with nothing to sync says nothing.
func TestEveryLaunchSyncsFirst(t *testing.T) {
	names := []string{"direct", "resume", "handoff", "ask", "race"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			launch := launches(t, h)[name]
			h.mustRun("sync")
			if _, errOut, code := launch(); code != 0 || strings.Contains(errOut, "config sync") {
				t.Fatalf("a launch with nothing to sync: exit %d\n%s", code, errOut)
			}
			h.write(servers, "[servers.probe]\ncommand = \"probe-bin\"\n")
			out, errOut, code := launch()
			if code != 0 {
				t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
			}
			for _, f := range []string{".claude.json", ".codex/config.toml", ".cursor/mcp.json"} {
				if got := readFile(t, h.path(f)); !strings.Contains(got, "probe-bin") {
					t.Errorf("%s did not get the server:\n%s", f, got)
				}
			}
			if !strings.Contains(errOut, "swrm: config synced · ") {
				t.Errorf("the launch did not say it synced:\n%s", errOut)
			}
			if name == "ask" && out != "codex fake-thread-1 read-only: look\n" {
				t.Errorf("the sync leaked into the answer: %q", out)
			}
		})
	}
}

func TestLaunchLeavesConfigsAloneWithAutoSyncOff(t *testing.T) {
	for name, manifest := range map[string]string{"off": "[sync]\nauto = false\n", "never synced": ""} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			if manifest != "" {
				h.mustRun("sync")
				h.write(".config/swrm/store/manifest.toml", manifest)
			}
			h.write(servers, "[servers.probe]\ncommand = \"probe-bin\"\n")
			if _, errOut, code := h.run("claude"); code != 0 || strings.Contains(errOut, "sync") {
				t.Fatalf("exit %d\n%s", code, errOut)
			}
			for _, f := range []string{".claude.json", ".codex/config.toml", ".cursor/mcp.json"} {
				if data, err := os.ReadFile(h.path(f)); err == nil && strings.Contains(string(data), "probe-bin") {
					t.Errorf("%s was written", f)
				}
			}
		})
	}
}

// A sync that cannot run, a sandbox refusing the write included, costs one
// line and never the launch.
func TestLaunchGoesOnWhenTheSyncFails(t *testing.T) {
	for name, breakIt := range map[string]func(h *Home){
		"broken manifest": func(h *Home) { h.write(".config/swrm/store/manifest.toml", "[sync]\nauto = true\nbogus = 1\n") },
		"broken servers":  func(h *Home) { h.write(servers, "[servers.probe]\nbogus = 1\n") },
		"broken vendor file": func(h *Home) {
			h.write(".cursor/mcp.json", "{broken")
		},
		"write refused": func(h *Home) {
			h.write(servers, "[servers.probe]\ncommand = \"probe-bin\"\n")
			if err := chmod(h.path(".config", "swrm", "store", ".sync.lock"), 0o400); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			h.write(servers, "[servers.first]\ncommand = \"first\"\n")
			h.mustRun("sync")
			breakIt(h)
			out, errOut, code := h.run("claude")
			if code != 0 || !strings.Contains(out, "fake-session-1") {
				t.Fatalf("claude did not start: exit %d\n%s\n%s", code, out, errOut)
			}
			if lines := strings.Count(errOut, "\n"); lines != 1 || !strings.Contains(errOut, "starting anyway") {
				t.Errorf("want one line about the sync, got:\n%s", errOut)
			}
		})
	}
}

// Ctrl-C during a sync that follows another command must stop it cleanly.
func TestCtrlCStopsASyncAfterAChangeCleanly(t *testing.T) {
	for name, args := range map[string][]string{
		"mcp add":     {"mcp", "add", "probe", "--cmd", "probe-bin", "--sync"},
		"profile add": {"profile", "add", "claude@work"},
		"launch":      {"claude"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			h.mustRun("sync")
			slow := t.TempDir()
			started := filepath.Join(slow, "started")
			if err := os.WriteFile(filepath.Join(slow, "claude"), []byte("#!/bin/sh\n: > '"+started+"'\nexec sleep 20\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			bin, err := swrmBinary()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, args...)
			cmd.Env, cmd.Dir = append(h.env(), "PATH="+slow+":/usr/bin:/bin"), h.Root
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(10 * time.Second); !fileExists(started); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					_ = cmd.Process.Kill()
					t.Fatalf("no sync started\n%s", stderr.String())
				}
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() || !strings.Contains(stderr.String(), "interrupted") {
				t.Errorf("%v\n%s", cmd.ProcessState, stderr.String())
			}
		})
	}
}

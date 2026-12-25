// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

//go:build unix

package e2e

import (
	"strings"
	"testing"
	"time"
)

// gone waits for text to leave the screen.
func (tm *terminal) gone(text string) {
	tm.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for strings.Contains(tm.screen(), text) {
		if time.Now().After(deadline) {
			tm.t.Fatalf("%q never left the screen:\n%s", text, tm.screen())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// A profile's whole life in the terminal, with a vendor login that takes the
// terminal over in the middle.
func TestTUIProfileLife(t *testing.T) {
	h := newHome(t)
	h.write(".claude/fake-login", "me@example.com")
	const wait = 15 * time.Second

	tm := startTUI(t, h)
	tm.waitFor("new chat", wait)
	tm.press("3", "me@example.com", wait)

	tm.press("n", "new claude profile", wait)
	tm.press("a", "new claude account", wait)
	tm.send("work\r")
	tm.send("\r")
	tm.send("\r")
	tm.waitFor("sign in to claude@work now?", wait)
	tm.send("y")
	tm.waitFor("work@example.com", wait) // the file the login left in the profile's own home

	tm.send("\r")
	tm.waitFor("switched claude to @work", wait)
	tm.send("b")
	tm.waitFor("now starts as @work", wait)
	if out := h.mustRun("profile", "show", "claude@work"); !strings.Contains(out, "(default)") || !strings.Contains(out, "work@example.com") || !strings.Contains(out, "folders") {
		t.Errorf("profile show after the screen's changes:\n%s", out)
	}

	tm.press("R", "rename claude@work", wait)
	tm.send("\x15job\r") // ctrl+u clears the name
	tm.waitFor("renamed claude@work to @job", wait)
	tm.waitFor("work@example.com", wait) // the login is keyed by the home, which stayed

	tm.press("d", "remove claude@job?", wait)
	tm.send("y")
	tm.waitFor("removed claude@job", wait)
	tm.gone("work@example.com")
	if out := h.mustRun("profile", "list"); strings.Contains(out, "job") || !strings.Contains(out, "me@example.com") {
		t.Errorf("profile list after the removal:\n%s", out)
	}
	if !fileExists(h.path(".config", "swrm", "accounts", "claude", "work", "fake-login")) {
		t.Error("removing the profile deleted its home")
	}
}

func TestProfileCommandsAskEachHomesOwnCLI(t *testing.T) {
	h := newHome(t)
	h.write(".claude/fake-login", "me@example.com")
	h.mustRun("profile", "add", "claude@work")
	if out := h.mustRun("profile", "list"); !strings.Contains(out, "signed out") || !strings.Contains(out, "me@example.com") {
		t.Errorf("a new account is not shown signed out:\n%s", out)
	}
	if out, _, _ := h.run("doctor"); !strings.Contains(out, "swrm profile login claude@work") {
		t.Errorf("doctor does not offer the login:\n%s", out)
	}
	h.mustRun("profile", "login", "claude@work")
	if out := h.mustRun("profile", "show", "claude@work"); strings.Contains(out, "signed out") || !strings.Contains(out, "work@example.com") {
		t.Errorf("after the login:\n%s", out)
	}
	if got := readFile(t, h.path(".claude", "fake-login")); got != "me@example.com" {
		t.Errorf("the profile's login replaced the standard one: %q", got)
	}
}

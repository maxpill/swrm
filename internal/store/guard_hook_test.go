// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each of these keeps the right command and switches the guard off, or lets a
// tool run when it times out.
func TestHookEntryThatWeakensTheGuardIsRegenerated(t *testing.T) {
	l := testLayout(t)
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"x\"]\ndecision=\"deny\"\nmessage=\"m\"\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	targets := hooksTargets(target)
	cmd, _, _, err := l.SyncHooks("claude", targets, "/bin/swrm", false)
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(cmd)
	file := func(group, handler string) string {
		return `{"hooks":{"PreToolUse":[{"matcher":"Bash|Monitor"` + group + `,"hooks":[{"command":` + string(quoted) + handler + `}]}]}}`
	}
	for _, tc := range []struct {
		name, group, handler string
		regenerated          bool
	}{
		{"what swrm writes", "", `,"type":"command","timeout":15`, false},
		{"no timeout", "", `,"type":"command"`, false},
		{"a raised timeout", "", `,"type":"command","timeout":60.5`, false},
		{"codex's own fields", "", `,"type":"command","timeout":600,"async":false,"statusMessage":"checking","additionalContextLimit":10`, false},
		{"a lowered timeout", "", `,"type":"command","timeout":1`, true},
		{"a timeout that is no number", "", `,"type":"command","timeout":"60"`, true},
		{"async", "", `,"type":"command","timeout":15,"async":true`, true},
		{"a condition", "", `,"type":"command","timeout":15,"if":"Bash(git *)"`, true},
		{"another type", "", `,"type":"prompt","timeout":15`, true},
		{"no type", "", `,"timeout":15`, true},
		{"a condition on the group", `,"if":"x"`, `,"type":"command","timeout":15`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, target, file(tc.group, tc.handler))
			if _, changed, _, err := l.SyncHooks("claude", targets, "/bin/swrm", false); err != nil || changed != tc.regenerated {
				t.Fatalf("changed = %v, err = %v, want changed = %v", changed, err, tc.regenerated)
			}
			if _, changed, _, _ := l.SyncHooks("claude", targets, "/bin/swrm", false); changed {
				t.Error("the second sync changed it again")
			}
			if n := strings.Count(read(t, target), "hook exec --cli"); n != 1 {
				t.Errorf("%d guard entries", n)
			}
		})
	}
}

// Claude Code runs the tool on any hook exit but 0 and 2, so a swrm that is
// killed or cannot start must still read as 2.
func TestHookCommandBlocksWhenSwrmDies(t *testing.T) {
	for body, want := range map[string]int{
		"exit 0":     0,
		"exit 2":     2,
		"exit 1":     2,
		"kill -9 $$": 2,
	} {
		bin := filepath.Join(t.TempDir(), "swrm")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		err := exec.Command("sh", "-c", hookCommand(bin, "claude", "/p/policy.toml")).Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != want {
			t.Errorf("swrm %q: the hook exits %d, want %d", body, code, want)
		}
	}
}

func TestDisableAllHooksStaysWithItsHome(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a", "settings.json"), filepath.Join(dir, "b", "settings.json")
	writeFile(t, src, `{"disableAllHooks":true,"theme":"dark"}`)
	if added, err := ClaudeSettingsParity(src, dst); err != nil || len(added) != 1 || added[0] != "theme" {
		t.Errorf("copied %v, %v: turning hooks off in one home turned the guard off in every profile", added, err)
	}
}

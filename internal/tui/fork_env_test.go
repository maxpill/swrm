// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

type fakeCodexForkAdapter struct{ fakeForkAdapter }

func (fakeCodexForkAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "codex", DisplayName: "codex", Binary: "codex"}
}

func (fakeCodexForkAdapter) ForkCommand(s adapter.Session) (process.Spec, error) {
	return process.Spec{Cmd: "codex", Args: []string{"fork", s.ID}, Dir: s.Cwd}, nil
}

func captureTabEnv(t *testing.T) *[]string {
	t.Helper()
	previousAdapters := slices.Clone(adapter.All())
	adapter.Reset([]adapter.Adapter{fakeCodexForkAdapter{}})
	previousOpenTab := openTab
	var got []string
	openTab = func(_, _ string, _ process.Spec, env []string) (string, error) {
		got = env
		return "", nil
	}
	t.Cleanup(func() {
		adapter.Reset(previousAdapters)
		openTab = previousOpenTab
	})
	return &got
}

func hasEnvVar(env []string, name string) bool {
	return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
}

func TestForkTabDropsAProfileHomeForADefaultHomeSession(t *testing.T) {
	sess := adapter.Session{
		CLI: "codex", ID: "s", Cwd: t.TempDir(),
		SourcePath: filepath.Join(t.TempDir(), "sessions", "rollout.jsonl"),
	}
	t.Setenv("CODEX_HOME", t.TempDir())

	t.Run("reader fork", func(t *testing.T) {
		env := captureTabEnv(t)
		msg, ok := forkCmd(sess, "a1", true)().(forkDoneMsg)
		if !ok || msg.err != nil || msg.launchErr != nil {
			t.Fatalf("forkCmd = %#v", msg)
		}
		if len(*env) == 0 || hasEnvVar(*env, "CODEX_HOME") {
			t.Fatal("the new tab would run under the profile home, or got no environment")
		}
	})

	t.Run("list fork through Forker", func(t *testing.T) {
		env := captureTabEnv(t)
		msg, ok := forkListCmd(sess, nil, newChatTarget{cli: "codex"}, "", false, true)().(forkListDoneMsg)
		if !ok || msg.err != nil || msg.launchErr != nil {
			t.Fatalf("forkListCmd = %#v", msg)
		}
		if len(*env) == 0 || hasEnvVar(*env, "CODEX_HOME") {
			t.Fatal("the new tab would run under the profile home, or got no environment")
		}
	})
}

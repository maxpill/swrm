// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func TestTask(t *testing.T) {
	conformance.Task(t, &Adapter{Home: t.TempDir()}, "01a29d52-1d97-7203-9d42-ff6ad1f68c5a", "PLUM")
}

func TestReadOnlyTaskLeavesTheUsersConfigAndKeepsTheModel(t *testing.T) {
	home := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("model = \"m\"\nmodel_reasoning_effort = \"high\"\napprovals_reviewer = \"auto_review\"\n[mcp_servers.x]\ncommand = \"x\"\n")
	a := &Adapter{Home: t.TempDir()}
	opts := adapter.TaskOptions{Dir: "/w", Env: []string{"CODEX_HOME=" + home}}
	spec, err := a.TaskCommand(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`approval_policy="never"`, "read-only", "--ignore-user-config", "--ignore-rules", "plugins", "apps", `model="m"`, `model_reasoning_effort="high"`} {
		if !slices.Contains(spec.Args, want) {
			t.Errorf("missing %s in %q", want, spec.Args)
		}
	}

	write("model_provider = \"azure\"\n")
	if _, err := a.TaskCommand(opts); err == nil || !strings.Contains(err.Error(), "azure") {
		t.Errorf("a provider the task would not load was dropped in silence: %v", err)
	}
	opts.Access = adapter.Write
	if spec, err := a.TaskCommand(opts); err != nil || slices.Contains(spec.Args, "--ignore-user-config") {
		t.Errorf("a writing task: %q %v", spec.Args, err)
	}
}

func TestACommandIsToldAsItStartsAndAsItWasTyped(t *testing.T) {
	for in, want := range map[string]string{
		`/bin/zsh -lc "go test ./... -run \"A|B\""`: `go test ./... -run "A|B"`,
		`bash -lc 'echo '\''hi'\'''`:                `echo 'hi'`,
		`/bin/zsh -lc ls`:                           `ls`,
		`git push -c x`:                             `git push -c x`,
	} {
		line, _ := json.Marshal(map[string]any{"type": "item.started", "item": map[string]string{"type": "command_execution", "command": in}})
		if ev := (&Adapter{}).ParseTaskEvent(line); ev.Tool == nil || ev.Tool.Summary != want {
			t.Errorf("%s: %+v", in, ev.Tool)
		}
	}
	if ev := (&Adapter{}).ParseTaskEvent([]byte(`{"type":"item.completed","item":{"type":"command_execution","command":"ls"}}`)); ev.Tool != nil {
		t.Error("the same command was told twice")
	}
}

func TestTaskFailure(t *testing.T) {
	a := &Adapter{}
	if ev := a.ParseTaskEvent([]byte(`{"type":"turn.failed","error":{"message":"usage limit"}}`)); !ev.Done || ev.Err != "usage limit" {
		t.Errorf("%+v", ev)
	}
	if ev := a.ParseTaskEvent([]byte(`{"type":"item.completed","item":{"type":"error","message":"a warning","severity":"warning"}}`)); ev != (adapter.TaskEvent{}) {
		t.Errorf("a warning counted: %+v", ev)
	}
}

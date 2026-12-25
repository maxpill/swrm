// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store"
)

func TestParseModelArgs(t *testing.T) {
	good := []struct {
		sub, args string
		want      modelOptions
	}{
		{"set", "claude opus", modelOptions{Target: "claude", Model: "opus"}},
		{"set", "claude@standard opus --no-sync", modelOptions{Target: "claude", Model: "opus", Sync: syncSkipped}},
		{"set", "claude@work opus --effort=high --sync", modelOptions{Target: "claude@work", Model: "opus", Effort: "high", Sync: syncForced}},
		{"set", "--effort low codex -- -odd", modelOptions{Target: "codex", Model: "-odd", Effort: "low"}},
		{"unset", "codex@work", modelOptions{Target: "codex@work"}},
	}
	for _, tt := range good {
		if got, err := parseModelArgs(tt.sub, strings.Fields(tt.args)); err != nil || got != tt.want {
			t.Errorf("%s %s = %+v, %v", tt.sub, tt.args, got, err)
		}
	}
	for _, bad := range [][]string{
		{"set", "claude"}, {"set", "claude", ""}, {"set", "claude", "a", "b"}, {"set", "claude", "a", "--effort"}, {"set", "claude", "a", "--effort="},
		{"set", "claude@", "a"}, {"set", "claude", "a", "--efort", "x"}, {"unset"}, {"unset", "claude", "opus"}, {"unset", "claude", "--effort", "x"},
	} {
		if got, err := parseModelArgs(bad[0], bad[1:]); err == nil {
			t.Errorf("%v accepted as %+v", bad, got)
		}
	}
}

func TestModelCommand(t *testing.T) {
	profile := profileSyncFixture(t, true)
	writeTestFile(t, claudePath("settings.json"), `{"model": "sonnet", "effortLevel": "high"}`)
	run := func(args ...string) string {
		t.Helper()
		out, errOut, err := capture(t, func() error { return runModel(args) })
		if err != nil {
			t.Fatalf("model %v: %v\n%s", args, err, errOut)
		}
		return out
	}
	if out := run(); !strings.Contains(out, "sonnet") || !strings.Contains(out, "not in the store yet") {
		t.Errorf("before a sync:\n%s", out)
	}
	if err := runProfile([]string{"add", "claude@work", "--home", profile}); err != nil {
		t.Fatal(err)
	}
	if err := runProfile([]string{"add", "claude@glm", "--env", "ANTHROPIC_BASE_URL=https://x.example"}); err != nil {
		t.Fatal(err)
	}
	run("set", "claude@work", "opus")
	if data, _ := os.ReadFile(filepath.Join(profile, "settings.json")); !strings.Contains(string(data), `"opus"`) || !strings.Contains(string(data), `"high"`) {
		t.Errorf("profile settings:\n%s", data)
	}
	run("set", "claude", "haiku", "--effort", "low", "--no-sync")
	out := run("list")
	for _, want := range []string{"claude@work", "opus", "haiku", "now sonnet, effort high"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	run("unset", "claude")
	if data, _ := os.ReadFile(claudePath("settings.json")); strings.Contains(string(data), "haiku") || strings.Contains(string(data), "sonnet") {
		t.Errorf("unset left a model:\n%s", data)
	}
	before, _ := os.ReadFile(store.Default().ModelsFile())
	for _, bad := range [][]string{{"set", "claude@nope", "x"}, {"set", "nope", "x"}, {"set", "claude@glm", "x"}, {"unset", "claude@nope"}, {"bogus"}, {"list", "x"}} {
		if err := runModel(bad); err == nil {
			t.Errorf("model %v was accepted", bad)
		}
	}
	if after, _ := os.ReadFile(store.Default().ModelsFile()); string(after) != string(before) {
		t.Error("a refused command changed the store")
	}
}

func TestModelSetRefusesAnEffortTheCLIHasNot(t *testing.T) {
	for _, target := range []string{"opencode", "antigravity"} {
		if err := changeModel(store.Layout{Root: t.TempDir()}, modelOptions{Target: target, Model: "x", Effort: "high"}); err == nil || !strings.Contains(err.Error(), "effort") {
			t.Errorf("%s: %v", target, err)
		}
	}
}

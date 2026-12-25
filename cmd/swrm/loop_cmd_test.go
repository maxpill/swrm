// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/loop"
)

func TestParseLoopArgs(t *testing.T) {
	now := time.Date(2026, 8, 28, 23, 0, 0, 0, time.UTC)
	o, targets, err := parseLoopArgs(strings.Split("fix one warning|claude@work=2|codex|--until|07:00|--rounds=3|--round-limit|30m|--here|--same-chat|--until-done|--no-awake", "|"), now)
	if err != nil {
		t.Fatal(err)
	}
	want := loop.Options{Prompt: "fix one warning", Until: now.Add(8 * time.Hour), Rounds: 3, RoundLimit: 30 * time.Minute, Place: loop.Here, SameChat: true, UntilDone: true}
	if !reflect.DeepEqual(o, want) || !reflect.DeepEqual(targets, []string{"claude@work=2", "codex"}) {
		t.Errorf("got %+v %v", o, targets)
	}
	if o, _, err := parseLoopArgs([]string{"-", "codex"}, now); err != nil || o.Prompt != "-" || o.Awake != loop.CanKeepAwake() || o.Place != loop.Auto {
		t.Errorf("defaults: %+v, %v", o, err)
	}
	for args, says := range map[string]string{
		"fix it":                              "at least one agent",
		"|codex":                              "a prompt",
		"fix it|codex|--until|noon":           "07:00",
		"fix it|codex|--until":                "needs a value",
		"fix it|codex|--rounds|0":             "number from 1",
		"fix it|codex|--round-limit|5":        "30m",
		"fix it|codex|--here|--worktrees":     "exclude each other",
		"fix it|codex|--yolo":                 "unknown flag",
		"-dangerous prompt|codex|--round|two": "unknown flag",
	} {
		if _, _, err := parseLoopArgs(strings.Split(args, "|"), now); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want %q", args, err, says)
		}
	}
}

func TestParseLoopTarget(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	useAdapters(t, &claude.Adapter{Home: t.TempDir()})
	// Without a profile it stays blank, so the folder's account and its failover apply.
	for arg, want := range map[string]loop.Want{
		"claude":        {CLI: "claude", Count: 1},
		"claude@work=3": {CLI: "claude", Profile: "work", Count: 3},
	} {
		if got, err := parseLoopTarget(arg); err != nil || got != want {
			t.Errorf("%s: %+v, %v", arg, got, err)
		}
	}
	for _, arg := range []string{"claude=0", "claude=x", "claude=", "nosuch=2", "claude@"} {
		if got, err := parseLoopTarget(arg); err == nil {
			t.Errorf("%s: %+v, want an error", arg, got)
		}
	}
}

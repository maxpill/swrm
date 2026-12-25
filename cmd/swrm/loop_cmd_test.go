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

func TestParseLoopChange(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	useAdapters(t, &claude.Adapter{Home: t.TempDir()})
	now := time.Date(2026, 8, 28, 23, 0, 0, 0, time.UTC)
	e, err := parseLoopChange(strings.Split("fix-one|--prompt|fix two|--until=07:00|--rounds|0|--add|claude@work=2", "|"), now)
	if err != nil {
		t.Fatal(err)
	}
	l := loop.Loop{Prompt: "fix one", Rounds: 5}
	for _, set := range e.set {
		set(&l)
	}
	if e.id != "fix-one" || l.Prompt != "fix two" || !l.Until.Equal(now.Add(8*time.Hour)) || l.Rounds != 0 ||
		!reflect.DeepEqual(e.add, []loop.Want{{CLI: "claude", Profile: "work", Count: 2}}) {
		t.Errorf("%+v %+v", e, l)
	}
	if e, err := parseLoopChange([]string{"x", "--until", "never"}, now); err != nil {
		t.Error(err)
	} else if e.set[0](&l); !l.Until.IsZero() {
		t.Errorf("%s", l.Until)
	}
	for args, says := range map[string]string{
		"x":                  "what to change",
		"--rounds|2":         "name a loop",
		"x|y|--rounds|2":     "unexpected",
		"x|--until":          "needs a value",
		"x|--until|noon":     "07:00",
		"x|--rounds|-1":      "0 for no limit",
		"x|--yolo|1":         "unknown flag",
		"x|--add|claude=two": "number from 1",
	} {
		if _, err := parseLoopChange(strings.Split(args, "|"), now); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want %q", args, err, says)
		}
	}
}

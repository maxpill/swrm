// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseAskArgs(t *testing.T) {
	base := askOptions{Timeout: defaultTimeout}
	with := func(f func(*askOptions)) askOptions { o := base; f(&o); return o }
	for in, want := range map[string]askOptions{
		"codex@work|review it": with(func(o *askOptions) { o.Target, o.Prompt = "codex@work", "review it" }),
		"codex|x|-|--write|--timeout=90s|--dir|/p|--json": with(func(o *askOptions) {
			o.Target, o.Prompt, o.Stdin, o.Write, o.Timeout, o.Dir, o.JSON = "codex", "x", true, true, 90*time.Second, "/p", true
		}),
		"codex|-":                          with(func(o *askOptions) { o.Target, o.Stdin = "codex", true }),
		"--continue|claude/1|go on":        with(func(o *askOptions) { o.Continue, o.Prompt = "claude/1", "go on" }),
		"codex|--|--help me":               with(func(o *askOptions) { o.Target, o.Prompt = "codex", "--help me" }),
		"http://127.0.0.1:1|x|--context|c": with(func(o *askOptions) { o.Target, o.Prompt, o.Context = "http://127.0.0.1:1", "x", "c" }),
	} {
		if got, err := parseAskArgs(strings.Split(in, "|")); err != nil || got != want {
			t.Errorf("%s: %+v %v", in, got, err)
		}
	}
	for in, want := range map[string]string{
		"codex":                     "usage",
		"codex|two|words":           "in quotes",
		"codex|x|--wirte":           "unknown flag",
		"codex|x|--write=false":     `unknown flag "--write=false"`,
		"codex|x|--timeout|soon":    "duration",
		"codex|x|--dir":             "needs a value",
		"codex|x|--context|c":       "A2A url",
		"--continue|a/1|x|--dir|/p": "own folder",
		"https://h|x|--write":       "server decides",
	} {
		if _, err := parseAskArgs(strings.Split(in, "|")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

func TestParseA2AArgs(t *testing.T) {
	got, err := parseA2AArgs(strings.Split("serve|codex@work|--dir|/p|--write|--port=0", "|"))
	if err != nil || got != (a2aOptions{Target: "codex@work", Dir: "/p", Write: true, Timeout: defaultTimeout}) {
		t.Errorf("%+v %v", got, err)
	}
	for in, want := range map[string]string{
		"":                          "usage",
		"serve|codex":               "--dir is required",
		"serve|--dir|/p":            "usage",
		"serve|a|b|--dir|/p":        "one agent",
		"serve|a|--dir|/p|--port|x": "port number",
		"serve|a|--host|0.0.0.0":    "unknown flag",
	} {
		if _, err := parseA2AArgs(strings.Split(in, "|")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

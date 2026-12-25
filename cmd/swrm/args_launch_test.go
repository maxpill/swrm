// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"strings"
	"testing"
)

func TestParseLaunchArgsOnlyConsumesLeadingSwrmFlags(t *testing.T) {
	got, err := parseLaunchArgs([]string{"--preset", "qwen", "fix", "--env", "X=1", "--preset", "other"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Preset != "qwen" || len(got.Env) != 0 {
		t.Errorf("consumed flags after the first vendor arg: %+v", got)
	}
	if !slices.Equal(got.Args, []string{"fix", "--env", "X=1", "--preset", "other"}) {
		t.Errorf("Args = %#v, want everything after the first vendor arg untouched", got.Args)
	}
}

func TestParseLaunchArgsVendorFlagWithEnvLikeValuePassesThrough(t *testing.T) {
	got, err := parseLaunchArgs([]string{"-p", "--env", "x"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Args, []string{"-p", "--env", "x"}) || got.Env != nil {
		t.Errorf("got %+v", got)
	}
}

func TestParseLaunchArgsVariantAndPresetConflict(t *testing.T) {
	if _, err := parseLaunchArgs([]string{"--variant", "a", "--preset", "b"}); err == nil {
		t.Error("--variant with --preset accepted")
	}
}

func TestParseLaunchArgsRejectsAnEmptyVariantName(t *testing.T) {
	for _, args := range [][]string{{"--variant="}, {"--variant", ""}, {"--preset="}} {
		if _, err := parseLaunchArgs(args); err == nil {
			t.Errorf("%q launched the default variant silently", args)
		}
	}
}

func TestHandoffBoolFlagsTakeNoValue(t *testing.T) {
	for _, flag := range []string{"--dry-run=false", "--full=false", "--print=0", "--summarize=no"} {
		err := runHandoff([]string{"claude/x", "--to", "codex", flag})
		if err == nil || !strings.Contains(err.Error(), "takes no value") {
			t.Errorf("%s: err = %v, want a refusal", flag, err)
		}
	}
}

// A pasted key in place of NAME=VALUE (or one whose base64 padding holds an =) must not be echoed back.
func TestLaunchEnvErrorNeverEchoesTheEntry(t *testing.T) {
	for _, spec := range []string{"sk-ant-api03-SECRETVALUE", "SECRET+VALUE==", "1SECRET=x"} {
		for _, args := range [][]string{{"--env", spec}, {"--env=" + spec}} {
			_, err := parseLaunchArgs(args)
			if err == nil {
				t.Fatalf("%q accepted", args)
			}
			if strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "NAME=VALUE") {
				t.Errorf("%q: %v", args, err)
			}
		}
	}
}

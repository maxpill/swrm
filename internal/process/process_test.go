// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package process

import (
	"slices"
	"testing"
)

func TestMergeEnvLastValueWins(t *testing.T) {
	got := MergeEnv(
		[]string{"ANTHROPIC_BASE_URL=https://old", "PATH=/bin"},
		[]string{"ANTHROPIC_BASE_URL=https://new", "QWEN_API_KEY=secret"},
		[]string{"ANTHROPIC_MODEL=qwen3.8-max", "ANTHROPIC_BASE_URL=https://final"},
	)
	want := []string{
		"ANTHROPIC_BASE_URL=https://final",
		"PATH=/bin",
		"QWEN_API_KEY=secret",
		"ANTHROPIC_MODEL=qwen3.8-max",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestMergeEnvIgnoresBareName(t *testing.T) {
	got := MergeEnv([]string{"FOO=bar", "BARE"}, []string{"BAZ=qux"})
	want := []string{"FOO=bar", "BAZ=qux"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestMergeEnvEmpty(t *testing.T) {
	if got := MergeEnv(nil); len(got) != 0 {
		t.Fatalf("expected empty result, got %#v", got)
	}
}

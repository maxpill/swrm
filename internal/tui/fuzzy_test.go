// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"
	"testing"
)

func TestFuzzyMatchSubsequence(t *testing.T) {
	for _, tc := range []struct {
		pattern, text string
		want          bool
	}{
		{"", "anything", true},
		{"abc", "a b c", true},
		{"abc", "acb", false},
		{"REF", "refactor", true}, // case-insensitive
		{"adapter", "adapter", true},
		{"xyz", "adapter", false},
	} {
		if _, _, ok := fuzzyMatch(tc.pattern, tc.text); ok != tc.want {
			t.Errorf("fuzzyMatch(%q, %q) = %v, want %v", tc.pattern, tc.text, ok, tc.want)
		}
	}
}

// Word starts and consecutive runs must outrank scattered letters, or the
// filter surfaces nonsense above the obvious answer.
func TestFuzzyMatchRanksWordStartsHighest(t *testing.T) {
	strong, _, ok1 := fuzzyMatch("sca", "scan adapters")
	weak, _, ok2 := fuzzyMatch("sca", "session cache")
	if !ok1 || !ok2 {
		t.Fatal("both should match")
	}
	if strong <= weak {
		t.Errorf("prefix match scored %d, scattered match %d — ranking is backwards", strong, weak)
	}
}

func TestFuzzyMatchReturnsAscendingHighlightIndices(t *testing.T) {
	text := "Refactor the adapter layer"
	_, idx, ok := fuzzyMatch("ada", text)
	if !ok {
		t.Fatal("no match")
	}
	if len(idx) != 3 {
		t.Fatalf("got %d indices, want 3", len(idx))
	}
	runes := []rune(text)
	for i, at := range idx {
		if at < 0 || at >= len(runes) {
			t.Fatalf("index %d out of range", at)
		}
		if i > 0 && at <= idx[i-1] {
			t.Errorf("indices not ascending: %v — highlighting would garble the text", idx)
		}
	}
}

func TestHighlightMatchPreservesEveryWord(t *testing.T) {
	tm := NewTheme()
	text := "Refactor the adapter layer"
	_, idx, _ := fuzzyMatch("ada", text)
	out := highlightMatch(tm.Ink(false), text, idx)
	stripped := strings.Map(func(r rune) rune {
		if r == '\x1b' {
			return -1
		}
		return r
	}, out)
	for _, word := range strings.Fields(text) {
		if !strings.Contains(stripped, word) {
			t.Errorf("highlighting dropped %q from %q", word, stripped)
		}
	}
}

func BenchmarkFuzzyFilter(b *testing.B) {
	titles := make([]string, 300)
	for i := range titles {
		titles[i] = "Refactor the adapter layer for session scanning number " + string(rune('a'+i%26))
	}
	b.ResetTimer()
	for b.Loop() {
		for _, t := range titles {
			fuzzyMatch("adaptscan", t)
		}
	}
}

func TestFuzzyMatchFoldsDiacriticsAndStaysAligned(t *testing.T) {
	if _, idx, ok := fuzzyMatch("usun", "Usuń plik"); !ok || len(idx) != 4 || idx[3] != 3 {
		t.Errorf("usun vs Usuń: ok=%v idx=%v", ok, idx)
	}
	// U+0130 lowercases to two runes under strings.ToLower.
	text := "İİİ abc"
	_, idx, ok := fuzzyMatch("abc", text)
	if !ok || len(idx) != 3 || []rune(text)[idx[0]] != 'a' {
		t.Errorf("misaligned: ok=%v idx=%v", ok, idx)
	}
}

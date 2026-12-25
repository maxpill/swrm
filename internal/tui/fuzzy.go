// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"

	"github.com/maxpill/swrm/internal/search"
)

// fuzzyMatch scores a subsequence match of pattern within text, returning the
// indices of the matched runes for highlighting.
//
// The scoring favours matches that start a word or follow a separator, and
// runs of consecutive characters — so "sca" ranks "scan adapters" above
// "session cache". Case- and diacritic-insensitive; an empty pattern matches everything.
func fuzzyMatch(pattern, text string) (score int, idx []int, ok bool) {
	if pattern == "" {
		return 0, nil, true
	}
	pat := []rune(search.Fold(pattern))
	src := []rune(text)
	lower := []rune(search.Fold(text))

	idx = make([]int, 0, len(pat))
	p := 0
	prevMatch := -2
	for i := 0; i < len(src) && p < len(pat); i++ {
		if lower[i] != pat[p] {
			continue
		}
		score += 1
		if i == prevMatch+1 {
			score += 5 // consecutive run
		}
		if i == 0 || isBoundary(src[i-1]) {
			score += 3 // start of a word
		}
		if src[i] == pat[p] {
			score += 1 // exact case
		}
		idx = append(idx, i)
		prevMatch = i
		p++
	}
	if p < len(pat) {
		return 0, nil, false
	}
	// Prefer shorter haystacks: a match in "sync" beats the same match buried
	// in a long path.
	score -= len(src) / 32
	return score, idx, true
}

func isBoundary(r rune) bool {
	switch r {
	case ' ', '-', '_', '/', '.', ':', '@', '#':
		return true
	}
	return false
}

// highlightMatch renders text with the matched runes styled in the row's ink.
// idx must be ascending indices into text's runes, as returned by fuzzyMatch.
func highlightMatch(ink rowInk, text string, idx []int) string {
	if len(idx) == 0 {
		return text
	}
	src := []rune(text)
	var b strings.Builder
	next := 0
	match := ink.Match()
	for i, r := range src {
		if next < len(idx) && idx[next] == i {
			b.WriteString(match.Render(string(r)))
			next++
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

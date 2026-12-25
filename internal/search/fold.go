// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var foldCache sync.Map

// foldRune lowercases r and strips its diacritic, strictly one rune to one
// rune: snippet code addresses folded text by rune offsets of the original.
func foldRune(r rune) rune {
	if r < 0x80 {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}
	if v, ok := foldCache.Load(r); ok {
		return v.(rune)
	}
	out := unicode.ToLower(r)
	if out == 'ł' { // no NFD decomposition
		out = 'l'
	} else if d := []rune(norm.NFD.String(string(out))); len(d) > 1 && !unicode.Is(unicode.Mn, d[0]) {
		onlyMarks := true
		for _, m := range d[1:] {
			onlyMarks = onlyMarks && unicode.Is(unicode.Mn, m)
		}
		if onlyMarks {
			out = d[0]
		}
	}
	foldCache.Store(r, out)
	return out
}

// Fold lowercases s and removes diacritics ("Usuń" -> "usun").
func Fold(s string) string { return strings.Map(foldRune, s) }

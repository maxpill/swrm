// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/search"
)

// findOrigin is where a find started: what esc goes back to, and where the
// first match is looked for from.
type findOrigin struct {
	query          string
	offset, cursor int
}

// matchSpot is where the current match is, down to its place in the line.
func (r *reader) matchSpot() spot {
	line := r.matches[r.matchAt]
	s := r.spotAt(line)
	if before, _, ok := strings.Cut(r.doc.plain[line], search.Fold(r.query)); ok {
		s.letters += countLetters(before)
	}
	return s
}

func (r *reader) matchOnScreen() bool {
	if len(r.matches) == 0 {
		return false
	}
	row := r.matches[r.matchAt] - r.vp.YOffset
	return row >= 0 && row < r.vp.Height
}

func (r *reader) nearestMatch(line int) int {
	i := sort.SearchInts(r.matches, line)
	if i > 0 && (i == len(r.matches) || line-r.matches[i-1] < r.matches[i]-line) {
		i--
	}
	return i
}

// inkMatch highlights each occurrence on a matching line, the current match more
// strongly. It reports false for a phrase the wrap split across two lines,
// which it can't ink.
func (r *reader) inkMatch(l, needle string, current bool) (string, bool) {
	cells, _ := styledCells(l, "")
	var folded []rune
	var owner []int
	for i, c := range cells {
		if i < markCol {
			continue
		}
		for _, ch := range search.Fold(c.text) {
			folded, owner = append(folded, ch), append(owner, i)
		}
	}
	pat := []rune(needle)
	inked := false
	for from := 0; len(pat) > 0; from += len(pat) {
		i := indexRunes(folded[from:], pat)
		if i < 0 {
			break
		}
		inked = true
		from += i
		for _, o := range owner[from : from+len(pat)] {
			cells[o].hit = true
		}
	}
	if !inked {
		return l, false
	}
	hit := r.t.Match.Underline(true)
	if current {
		hit = r.t.Match.Reverse(true)
	}
	return joinCells(cells, hit), true
}

func indexRunes(s, sub []rune) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

// applyQuery recomputes the matching lines for the current query.
func (r *reader) applyQuery() {
	r.matches, r.matchAt = nil, 0
	if r.query == "" {
		return
	}
	needle := search.Fold(r.query)
	phrase := strings.Contains(needle, " ")
	plain := r.doc.plain
	for i, l := range plain {
		// A phrase the wrap split across two lines counts on the first of them.
		if strings.Contains(l, needle) ||
			phrase && i+1 < len(plain) && strings.Contains(l+" "+plain[i+1], needle) && !strings.Contains(plain[i+1], needle) {
			r.matches = append(r.matches, i)
		}
	}
}

// findFrom jumps to the first match at or below a line, wrapping to the top.
func (r *reader) findFrom(line int) {
	r.matchAt = sort.SearchInts(r.matches, line)
	if r.matchAt == len(r.matches) {
		r.matchAt = 0
	}
	r.jumpToMatch()
}

// jumpToMatch scrolls the current match into view and moves the message
// cursor onto it.
func (r *reader) jumpToMatch() {
	if len(r.matches) == 0 {
		return
	}
	r.matchAt = ((r.matchAt % len(r.matches)) + len(r.matches)) % len(r.matches)
	line := r.matches[r.matchAt]
	r.scrollTo(line)
	r.cursorMsg = r.msgAt(line)
}

// stepMatch moves to the next (dir 1) or previous (dir -1) match from what is
// on screen: after scrolling away, n finds the next match below, not the one
// after wherever the last jump was.
func (r *reader) stepMatch(dir int) {
	if len(r.matches) == 0 {
		return
	}
	top, bottom := r.vp.YOffset, r.vp.YOffset+r.vp.Height
	from := r.matches[min(r.matchAt, len(r.matches)-1)]
	if from < top || from >= bottom {
		from = top - 1
		if dir < 0 {
			from = bottom
		}
	}
	if dir > 0 {
		r.matchAt = sort.SearchInts(r.matches, from+1)
	} else {
		r.matchAt = sort.SearchInts(r.matches, from) - 1
	}
	r.jumpToMatch()
}

// updateFind searches as you type, from where the find was opened. enter keeps
// the match and opens whatever was hiding others; esc puts everything back.
func (r *reader) updateFind(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		r.searching = false
		r.search.Blur()
		if r.query == "" && r.before.query == "" {
			return nil
		}
		r.seek, r.found = r.query != "", true
		return r.renderCmd()
	case "esc":
		r.searching = false
		r.search.Blur()
		r.query = r.before.query
		r.applyQuery()
		r.backToOrigin()
		return nil
	}
	var cmd tea.Cmd
	r.search, cmd = r.search.Update(msg)
	if q := strings.TrimSpace(r.search.Value()); q != r.query {
		r.query = q
		r.applyQuery()
		if len(r.matches) == 0 {
			r.backToOrigin()
		} else {
			r.findFrom(r.before.offset)
		}
	}
	return cmd
}

func (r *reader) backToOrigin() {
	r.vp.SetYOffset(r.before.offset)
	r.cursorMsg = r.before.cursor
	r.matchAt = max(0, min(sort.SearchInts(r.matches, r.before.offset), len(r.matches)-1))
}

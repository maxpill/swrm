// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// styledCell is one grapheme with the SGR sequences in force on it.
type styledCell struct {
	text, style string
	width       int
	hit         bool
}

// styledCells splits a line into cells, starting in the style the previous line
// left open, and returns the style this one leaves open.
func styledCells(l, style string) ([]styledCell, string) {
	out := make([]styledCell, 0, len(l))
	var state byte
	for len(l) > 0 {
		seq, w, n, next := ansi.DecodeSequence(l, state, nil)
		l, state = l[n:], next
		switch {
		case w > 0:
			out = append(out, styledCell{text: seq, style: style, width: w})
		case seq == "\x1b[0m" || seq == "\x1b[m":
			style = ""
		case strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m"):
			style += seq
		case seq[0] >= ' ': // a combining mark or a joiner of its own
			out = append(out, styledCell{text: seq, style: style})
		}
	}
	return out, style
}

// joinCells writes cells back with every style closed at the end of its run, so
// a line can be drawn beside others without its colour reaching them.
func joinCells(cells []styledCell, hit lipgloss.Style) string {
	var b strings.Builder
	for i := 0; i < len(cells); {
		j := i
		var run strings.Builder
		for ; j < len(cells) && cells[j].style == cells[i].style && cells[j].hit == cells[i].hit; j++ {
			run.WriteString(cells[j].text)
		}
		switch {
		case cells[i].hit:
			b.WriteString(hit.Render(run.String()))
		case cells[i].style != "":
			b.WriteString(cells[i].style + run.String() + "\x1b[0m")
		default:
			b.WriteString(run.String())
		}
		i = j
	}
	return b.String()
}

// flowMin is the narrowest flow wraps to.
const flowMin = 10

// flow wraps styled text at spaces and hangs the rest of a line under its list
// item or quote.
func flow(s string, width int) string {
	width = max(flowMin, width)
	var out []string
	style := ""
	for _, l := range strings.Split(expandTabs(strings.ToValidUTF8(s, "\uFFFD")), "\n") {
		if style == "" && len(l) <= width && !strings.Contains(l, "\x1b") {
			out = append(out, strings.TrimRight(l, " "))
			continue
		}
		var cells []styledCell
		cells, style = styledCells(l, style)
		cells = trimCells(cells)
		hang := hangingIndent(cells, width)
		cells = splitWide(cells, width-len(hang))
		var lead []styledCell
		for skip := len(hang); ; skip = 0 {
			cut := wrapPoint(cells, skip, width-len(lead))
			out = append(out, joinCells(trimCells(slices.Concat(lead, cells[:cut])), lipgloss.Style{}))
			cells = cells[cut:]
			for len(cells) > 0 && cells[0].text == " " {
				cells = cells[1:]
			}
			if len(cells) == 0 {
				break
			}
			lead = hang
		}
	}
	return strings.Join(out, "\n")
}

// splitWide breaks up a grapheme no line has room for: a run of spacing marks is
// one, however long.
func splitWide(cells []styledCell, room int) []styledCell {
	wide := func(c styledCell) bool { return c.width > room }
	if !slices.ContainsFunc(cells, wide) {
		return cells
	}
	var out []styledCell
	for _, c := range cells {
		if !wide(c) {
			out = append(out, c)
			continue
		}
		for _, r := range c.text {
			out = append(out, styledCell{text: string(r), style: c.style, width: ansi.StringWidth(string(r))})
		}
	}
	return out
}

func trimCells(cells []styledCell) []styledCell {
	for len(cells) > 0 && cells[len(cells)-1].text == " " {
		cells = cells[:len(cells)-1]
	}
	return cells
}

// wrapPoint is how many cells go on this line: up to the last space that fits,
// or as many as fit when one word is wider than the line. The first skip cells
// are indent, not a place to break.
func wrapPoint(cells []styledCell, skip, width int) int {
	used, space := 0, 0
	for i, c := range cells {
		if c.text == " " && i > skip {
			space = i
		}
		if used += c.width; used > width {
			if space > 0 {
				return space
			}
			return max(i, 1)
		}
	}
	return len(cells)
}

var listMarker = regexp.MustCompile(`^ *(?:(?:[•*-]|\d{1,3}[.)]) (?:\[.\] )?)?`)

// hangingIndent is what the second line of a wrapped line starts with: quote
// bars are repeated, a bullet or a number becomes spaces.
func hangingIndent(cells []styledCell, width int) []styledCell {
	var plain strings.Builder
	for _, c := range cells {
		plain.WriteString(c.text)
	}
	var hang []styledCell
	rest := plain.String()
	for {
		spaces := len(rest) - len(strings.TrimLeft(rest, " "))
		if !strings.HasPrefix(rest[spaces:], "│ ") {
			break
		}
		hang = append(hang, cells[len(hang):len(hang)+spaces+2]...)
		rest = rest[spaces+len("│ "):]
	}
	for range len([]rune(listMarker.FindString(rest))) {
		hang = append(hang, styledCell{text: " ", width: 1})
	}
	if len(hang) > width/2 {
		return nil
	}
	return hang
}

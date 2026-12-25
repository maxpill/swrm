// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"sort"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
)

const (
	// railMinWidth is the terminal width the prompt rail appears at.
	railMinWidth = 120
	// railSep is the rule between the rail and the text.
	railSep = 2
	// barCols is the scrollbar and the gap before it.
	barCols = 2
	// readerMeasure caps the text width: prose stops being readable long before
	// a wide terminal runs out.
	readerMeasure = 120
)

func (r *reader) railFits() bool { return r.width >= railMinWidth && r.prompts >= 2 }

// railWidth is the prompt rail's width, 0 when it is off.
func (r *reader) railWidth() int {
	if r.noRail || !r.railFits() {
		return 0
	}
	return min(40, max(28, r.width/4))
}

func (r *reader) railCols() int {
	if w := r.railWidth(); w > 0 {
		return w + railSep
	}
	return 0
}

// window is the part of the document on screen, with the cursor message marked
// in the gutter and matches inked. Both are drawn here rather than kept in the
// document, so moving them costs a screenful whatever the transcript's size.
func (r *reader) window() []string {
	top := r.vp.YOffset
	end := min(top+r.vp.Height, len(r.doc.lines))
	from, to := r.cursorLines()
	needle := search.Fold(r.query)
	out := make([]string, 0, max(0, end-top))
	for ln := top; ln < end; ln++ {
		l := strings.TrimPrefix(r.doc.lines[ln], readerGutter)
		cursor, hit := " ", " "
		if ln >= from && ln < to {
			cursor = r.t.Cursor.Render("▎")
		}
		if i := sort.SearchInts(r.matches, ln); i < len(r.matches) && r.matches[i] == ln {
			var inked bool
			if l, inked = r.inkMatch(l, needle, i == r.matchAt); !inked {
				hit = r.t.Match.Render("›")
			}
		}
		out = append(out, strings.TrimRight(cursor+hit+l, " "))
	}
	return out
}

// cursorLines is the line range of the cursor message, less the blank after it.
func (r *reader) cursorLines() (from, to int) {
	if len(r.msgs) < 2 || r.cursorMsg >= len(r.doc.msgLine) {
		return 0, 0
	}
	from, to = r.doc.msgLine[r.cursorMsg], len(r.doc.lines)
	for _, ln := range r.doc.msgLine[r.cursorMsg:] {
		if ln > from {
			to = ln
			break
		}
	}
	for to > from+1 && r.doc.lines[to-1] == "" {
		to--
	}
	return from, to
}

func (r *reader) view(f Frame) string {
	t := f.T
	switch {
	case r.err != nil:
		return "  " + t.Err.Render(r.err.Error())
	case r.loading && len(r.msgs) == 0:
		return "  " + t.Faint.Render("reading the transcript…")
	case len(r.msgs) == 0:
		return "  " + t.Faint.Render("this transcript has no readable turns")
	case r.doc.lines == nil:
		return "  " + t.Faint.Render("rendering…")
	}
	return strings.Join(r.body(), "\n")
}

// header takes the place of the screen tabs: what is open, and the line under
// it that says where in it you are.
func (r *reader) header(t *Theme, width int) string {
	return r.titleLine(t, width) + "\n" + r.subline(t, width)
}

// titleLine is what is open: the title, then where it came from.
func (r *reader) titleLine(t *Theme, width int) string {
	title := onOneLine(r.sess.Title)
	if title == "" {
		title = "(untitled)"
	}
	meta := []string{t.CLI(r.sess.CLI).Render(r.sess.CLI)}
	if r.sess.Model != "" {
		meta = append(meta, t.Dim.Render(onOneLine(adapter.ShortModel(r.sess.Model))))
	}
	if r.sess.Branch != "" {
		meta = append(meta, t.Dim.Render("⎇ "+onOneLine(r.sess.Branch)))
	}
	if r.sess.Cwd != "" {
		meta = append(meta, t.Faint.Render(onOneLine(tildePath(r.sess.Cwd, r.home))))
	}
	if !r.sess.LastActiveAt.IsZero() {
		meta = append(meta, t.Faint.Render(relTime(r.sess.LastActiveAt)))
	}
	line := t.Dim.Render("swrm") + "  " + t.Title.Render(clip(title, max(20, width-24))) + "   " + strings.Join(meta, t.Faint.Render(" · "))
	return clip(line, width)
}

// subline is the question being asked, or the prompt whose answer fills the
// screen once the prompt itself has scrolled off.
func (r *reader) subline(t *Theme, width int) string {
	switch {
	case r.searching:
		return readerGutter + t.Dim.Render("find /") + r.search.View()
	case r.confirmFork:
		return readerGutter + r.forkPrompt(t, width-len(readerGutter))
	}
	top := r.vp.YOffset
	i := sort.Search(len(r.doc.exchanges), func(i int) bool { return r.doc.exchanges[i].line > top }) - 1
	if i < 0 || r.doc.exchanges[i].number == 0 || r.doc.exchanges[i].line >= top {
		return ""
	}
	ex := r.doc.exchanges[i]
	lead := strings.Repeat(" ", r.railCols()) + readerGutter + t.Cursor.Render("❯") + " "
	return lead + t.Dim.Render(clip(ex.prompt, r.vp.Width-len(readerGutter)-markCol))
}

// body is the rail, the visible text and the scrollbar, line by line.
func (r *reader) body() []string {
	lines, rail := r.window(), r.railLines()
	bar := scrollbar(r.t, r.vp.TotalLineCount(), r.vp.Height, r.vp.YOffset, r.matches)
	if bar == nil && rail == nil {
		return lines
	}
	sep := r.t.Rule.Render(" │")
	textCols := r.width - r.railCols() - 1
	out := make([]string, r.vp.Height)
	for i := range out {
		if rail != nil {
			out[i] = rail[i] + sep
		}
		if i < len(lines) {
			out[i] += lines[i]
		}
		if bar != nil {
			out[i] = pad(out[i], r.railCols()+textCols) + bar[i]
		}
	}
	return out
}

// scrollbar is the last column, nil when everything fits: a thumb sized and
// placed by how much is on screen, and find matches dotted above and below it,
// or tinting it where it covers them.
func scrollbar(t *Theme, total, h, offset int, matches []int) []string {
	if total <= h {
		return nil
	}
	thumb := max(1, h*h/total)
	span := total - h
	top := (offset*(h-thumb) + span/2) / span
	out := make([]string, h)
	for i := range out {
		out[i] = " "
		if i >= top && i < top+thumb {
			out[i] = t.Dim.Render("┃")
		}
	}
	hit := make([]bool, h)
	for _, ln := range matches {
		hit[min(h-1, ln*h/total)] = true
	}
	for i, ok := range hit {
		if !ok {
			continue
		}
		mark := "•"
		if i >= top && i < top+thumb {
			mark = "┃"
		}
		out[i] = t.Match.Render(mark)
	}
	return out
}

// railLines lists your prompts down the left edge, the one on screen barred:
// the table of contents of a conversation that is mostly the agent's. nil when
// the rail is off.
func (r *reader) railLines() []string {
	w := r.railWidth()
	if w == 0 {
		return nil
	}
	exs, start, cur := r.railWindow()
	out := make([]string, r.vp.Height)
	var when stamper
	if start > 0 {
		when.next(exs[start-1].at)
	}
	for i := range out {
		if start+i >= len(exs) {
			out[i] = strings.Repeat(" ", w)
			continue
		}
		ex := exs[start+i]
		stamp := readerGutter + pad(when.next(ex.at), stampWidth) + " "
		text := clip(ex.prompt, w-len(stamp))
		if start+i == cur {
			out[i] = r.t.Highlight.Render(pad(stamp+text, w))
			continue
		}
		out[i] = pad(r.t.Faint.Render(stamp)+r.t.Dim.Render(text), w)
	}
	return out
}

// stampWidth fits "Dec 17".
const stampWidth = 6

// stamper times a list of prompts: the clock, or the date where it changes.
type stamper struct{ day string }

func (s *stamper) next(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	at = at.Local()
	if day := at.Format("Jan 2"); day != s.day {
		s.day = day
		return day
	}
	return at.Format("15:04")
}

// railWindow is the prompts, the first one the rail shows and the current one.
// The current one is kept mid-height, so the list scrolls around it.
func (r *reader) railWindow() (exs []exchange, start, cur int) {
	exs = r.doc.exchanges
	cur = r.exchangeOf(r.cursorMsg)
	if len(exs) > 0 && exs[0].number == 0 {
		exs, cur = exs[1:], cur-1
	}
	start = max(0, min(cur-r.vp.Height/2, len(exs)-r.vp.Height))
	return exs, start, cur
}

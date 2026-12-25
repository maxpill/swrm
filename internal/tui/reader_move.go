// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"sort"

	tea "github.com/charmbracelet/bubbletea"
)

// msgAt is the message a doc line belongs to; of several sharing a line, the
// last.
func (r *reader) msgAt(line int) int {
	return msgAt(r.doc.msgLine, line)
}

func msgAt(msgLine []int, line int) int {
	return max(0, sort.Search(len(msgLine), func(i int) bool { return msgLine[i] > line })-1)
}

// exchangeOf is the index of the exchange message i belongs to, -1 for none.
func (r *reader) exchangeOf(i int) int {
	return sort.Search(len(r.doc.exchanges), func(j int) bool { return r.doc.exchanges[j].start > i }) - 1
}

// syncCursor puts the message cursor on what the user is looking at after a
// free scroll, so the status, [ / ] and fork-here all mean the screen.
func (r *reader) syncCursor() {
	switch {
	case len(r.doc.msgLine) == 0, r.vp.TotalLineCount() <= r.vp.Height:
	case r.vp.AtTop():
		r.cursorMsg = 0
	case r.vp.AtBottom():
		r.cursorMsg = len(r.doc.msgLine) - 1
	default:
		r.cursorMsg = r.msgAt(r.vp.YOffset + r.vp.Height/3)
	}
}

func (r *reader) scrollTo(line int) {
	r.vp.SetYOffset(max(0, line-r.vp.Height/3))
}

// moveMsg steps the message cursor and scrolls its start into view. Messages
// brief hides share a line and are one step.
func (r *reader) moveMsg(delta int) {
	lines := r.doc.msgLine
	for i := r.cursorMsg + delta; i >= 0 && i < len(lines); i += delta {
		if lines[i] != lines[r.cursorMsg] {
			r.scrollTo(lines[i])
			r.cursorMsg = i
			return
		}
	}
}

// movePrompt jumps to the previous (dir -1) or next (dir 1) prompt of yours:
// in an agent session the replies outnumber them many times over.
func (r *reader) movePrompt(dir int) {
	for i := r.exchangeOf(r.cursorMsg); i >= 0 && i < len(r.doc.exchanges); i += dir {
		ex := r.doc.exchanges[i]
		if ex.number > 0 && (dir > 0 && ex.start > r.cursorMsg || dir < 0 && ex.start < r.cursorMsg) {
			r.gotoExchange(ex)
			return
		}
	}
	if dir < 0 {
		r.note = "no earlier prompt"
	} else {
		r.note = "no later prompt"
	}
}

// gotoExchange puts a prompt at the top of the screen: what follows it is why
// you jumped.
func (r *reader) gotoExchange(ex exchange) {
	r.vp.SetYOffset(ex.top)
	r.cursorMsg = ex.start
}

// openMore shows more of the cursor message, and folds it once there is no more.
// In brief it is the exchange that opens, since most of it has no line of its own.
func (r *reader) openMore() tea.Cmd {
	if r.cursorMsg >= len(r.doc.cut) {
		return nil
	}
	if i := r.exchangeOf(r.cursorMsg); r.detail == detailBrief && i >= 0 {
		ex := r.doc.exchanges[i]
		opened := r.open[ex.start] > 0
		for j := ex.start; j < ex.end; j++ {
			r.open[j] = 1
			if opened {
				delete(r.open, j)
			}
		}
		return r.renderCmd()
	}
	if r.doc.cut[r.cursorMsg] {
		r.open[r.cursorMsg]++
	} else {
		delete(r.open, r.cursorMsg)
	}
	return r.renderCmd()
}

// click selects what is under the mouse: a prompt on the rail, or the message
// a line of text belongs to. One on a tool call opens all of it, and folds it
// again. y counts from the first line under the header.
func (r *reader) click(x, y int) tea.Cmd {
	if y < 0 || y >= r.vp.Height || len(r.doc.msgLine) == 0 {
		return nil
	}
	if x < r.railCols() {
		if exs, start, _ := r.railWindow(); start+y < len(exs) {
			r.gotoExchange(exs[start+y])
		}
		return nil
	}
	ln := r.vp.YOffset + y
	if ln >= len(r.doc.lines) {
		return nil
	}
	r.cursorMsg = r.msgAt(ln)
	i := slices.IndexFunc(r.doc.calls, func(c callSpan) bool { return ln >= c.top && ln < c.end })
	if i < 0 {
		return nil
	}
	call := r.doc.calls[i].callRef
	if r.openCalls[call] {
		delete(r.openCalls, call)
	} else {
		r.openCalls[call] = true
	}
	return r.renderCmd()
}

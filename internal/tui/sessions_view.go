// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/live"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

// peekUp and peekDown scroll the preview pane without leaving the list.
var (
	peekUp   = key.NewBinding(key.WithKeys("shift+up"), key.WithHelp("shift+↑/↓", "scroll the chat"))
	peekDown = key.NewBinding(key.WithKeys("shift+down"))
)

// paneWidth is the preview pane's share of the terminal.
func (s *sessionsScreen) paneWidth() int { return max(10, s.width-listPane(s.width)-3) }

func (s *sessionsScreen) previewSelected() tea.Cmd {
	cur, ok := s.selected()
	if !ok {
		s.cancelPreview()
		s.previewSel, s.previewOf = "", ""
		return nil
	}
	var cmds []tea.Cmd
	key := previewKey(cur)
	if key != s.previewSel {
		s.cancelPreview()
		s.previewSel = key
	}
	// Keyed by fingerprint too: a rescan that changed the transcript repaints.
	if s.previewOf != key || s.pane.width != s.paneWidth() {
		ex, ok := s.previews.get(key)
		if ok {
			s.showPreview(key, ex)
		} else {
			s.showPreview("", excerpt{lines: []string{s.t.Faint.Render("loading…")}})
		}
		if ex.width != s.paneWidth() && s.previewCancel == nil {
			var ctx context.Context
			ctx, s.previewCancel = context.WithCancel(context.Background())
			cmds = append(cmds, s.previewCmd(ctx, cur))
		}
	}
	return tea.Batch(append(cmds, s.schedulePrefetch())...)
}

// schedulePrefetch stops the neighbour reads in flight and starts the next
// batch once the cursor has rested, so a row crossed on the way starts no read.
func (s *sessionsScreen) schedulePrefetch() tea.Cmd {
	if s.prefetchCancel != nil {
		s.prefetchCancel()
		s.prefetchCancel = nil
	}
	s.prefetchSeq++
	seq := s.prefetchSeq
	return tea.Tick(prefetchDebounce, func(time.Time) tea.Msg { return prefetchTickMsg{seq: seq} })
}

// showPreview puts a conversation in the pane at its last answer, with the work
// that led to it above. One only laid out anew for another width stays where the
// user had it.
func (s *sessionsScreen) showPreview(key string, ex excerpt) {
	old, top, same := s.pane, s.paneTop, key != "" && s.previewOf == key
	s.pane, s.previewOf = ex, key
	s.paneTop = ex.land - s.paneRows()/3
	if same && len(old.msgLine) > 0 {
		i := msgAt(old.msgLine, top)
		s.paneTop = ex.msgLine[i] + top - old.msgLine[i]
	}
	s.peek(0)
}

// paneRows is how many lines of conversation fit under the pinned header.
func (s *sessionsScreen) paneRows() int {
	cur, _ := s.selected()
	return max(1, s.height-chromeHeight-len(s.previewHead(cur)))
}

// peek scrolls the preview pane.
func (s *sessionsScreen) peek(delta int) {
	s.paneTop = max(0, min(s.paneTop+delta, len(s.pane.lines)-s.paneRows()))
}

// viewPreview is the selected session beside the list: what it is, and its
// conversation scrolling under that.
func (s *sessionsScreen) viewPreview(rows int) string {
	cur, ok := s.selected()
	if !ok {
		return ""
	}
	out, width := s.previewHead(cur), s.paneWidth()
	rows = max(1, rows-len(out))
	top := max(0, min(s.paneTop, len(s.pane.lines)-rows))
	bar := scrollbar(s.t, len(s.pane.lines), rows, top, nil)
	for i, l := range s.pane.lines[top:min(top+rows, len(s.pane.lines))] {
		l = clip(l, width-1)
		if bar != nil {
			l = pad(l, width-1) + bar[i]
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// cancelPreview stops the selected session's render in flight.
func (s *sessionsScreen) cancelPreview() {
	if s.previewCancel != nil {
		s.previewCancel()
		s.previewCancel = nil
	}
}

// neighbors returns the sessions within prefetchRadius of the cursor.
func (s *sessionsScreen) neighbors() []adapter.Session {
	lo := max(0, s.cursor-prefetchRadius)
	hi := min(len(s.rows), s.cursor+prefetchRadius+1)
	out := make([]adapter.Session, 0, hi-lo)
	for i := lo; i < hi; i++ {
		if i != s.cursor && !s.rows[i].isHeader && !s.rows[i].isNewChat {
			out = append(out, s.rows[i].session)
		}
	}
	return out
}

// Header is the open transcript's own title.
func (s *sessionsScreen) Header(width int) string {
	if s.reader == nil || s.handoff != nil || s.exportPicker != nil {
		return ""
	}
	return s.reader.header(s.t, width)
}

func (s *sessionsScreen) View(f Frame) string {
	if s.handoff != nil {
		return s.handoff.View(f, s.spin.View())
	}
	if s.forkList != nil {
		return s.viewList(f, f.Height-2) + "\n\n" + s.forkList.prompt(f.T, f.Width)
	}
	if s.exportPicker != nil {
		return s.viewExportPicker(f)
	}
	if s.reader != nil {
		// The reader takes the whole frame: it replaces the list rather than
		// sitting beside it, so there is no two-pane split here.
		return s.reader.view(f)
	}
	if s.filtering {
		line := f.T.Dim.Render("find /") + s.filter.View()
		// An invisible syntax is an unused syntax, so the keys are named while
		// the box is still empty.
		if s.filter.Value() == "" {
			line += f.T.Faint.Render("   cli:  project:  branch:  model:  after:  before:")
		}
		return clip(line, f.Width) + "\n" + s.viewList(f, f.Height-1)
	}
	if s.tagging {
		return s.viewWithInput(f, "tag ", s.tag.View())
	}
	if s.confirmTrash {
		cur := s.trashTarget
		tail := fmt.Sprintf(" out of %s into swrm's trash?  [y/n]", cur.CLI)
		prompt := f.T.Warn.Render("move " + clip(cur.Title, min(40, f.Width-len("move ")-len(tail))) + tail)
		return s.viewList(f, f.Height-2) + "\n\n" + prompt
	}
	if s.exportPicker != nil {
		return s.viewExportPicker(f)
	}
	if s.accountPicker != nil {
		rows := f.Height - 2
		if s.note != "" {
			rows -= 2
		}
		out := s.accountPicker.View(f.T, f.Width, rows, s.now())
		if s.note != "" {
			out += "\n\n  " + f.T.Dim.Render(s.note)
		}
		return out
	}
	return s.viewList(f, f.Height)
}

// viewWithInput reserves the top line for an active text input.
func (s *sessionsScreen) viewWithInput(f Frame, prompt, input string) string {
	return f.T.Dim.Render(prompt) + input + "\n" + s.viewList(f, f.Height-1)
}

// listWidth is the list pane's share of the terminal.
func (s *sessionsScreen) listWidth(width int) int {
	if width < minSplit {
		return width
	}
	return listPane(width)
}

func (s *sessionsScreen) viewList(f Frame, rows int) string {
	t := f.T
	rows = max(0, rows)
	listWidth := s.listWidth(f.Width)
	start, end := listWindowOffset(s.cursor, len(s.rows), rows, s.windowStart)
	s.windowStart = start
	lines := make([]string, 0, end-start+1)
	for i := start; i < end; i++ {
		lines = append(lines, s.renderRow(t, i, listWidth))
	}
	// The action row means the list is never empty, so say why there is
	// nothing else here.
	if s.countSessions() == 0 {
		hint := "no sessions yet — press r to rescan\nnew here? run `swrm wizard`"
		switch {
		case s.scanning > 0:
			hint = "scanning…"
		case s.filter.Value() != "":
			hint = "nothing matches " + s.filter.Value()
			if s.indexing {
				hint = "reading conversations…"
			}
		case s.scope != "":
			hint = "no sessions in " + tildePath(s.scope, s.home) + " — . shows all"
		}
		lines = append(lines, "")
		lines = append(lines, wrapped(t.Faint, "  ", hint, f.Width))
	}
	list := strings.Join(lines, "\n")

	if f.Width < minSplit {
		return list
	}
	return twoPane(t, f.Width, rows, list, s.viewPreview(rows))
}

func (s *sessionsScreen) renderRow(t *Theme, i, width int) string {
	r := s.rows[i]
	on := i == s.cursor
	ink := t.Ink(on)
	if r.isNewChat {
		// The chevrons say the backend is changeable without spending a line
		// on a hint; they only appear where they are actionable.
		// Not CLIBadge: its column padding would strand the closing chevron
		// behind trailing spaces, and nothing here needs to align with the
		// session rows below.
		target, ok := s.newChatTarget(s.newChatBackend)
		backendName := s.newChatBackend
		cliID := s.newChatBackend
		if ok {
			backendName = target.label
			cliID = target.cli
		}
		backend := ink.CLI(cliID).Render(backendName)
		if on {
			backend = ink.Faint().Render("‹ ") + backend + ink.Faint().Render(" ›")
		} else {
			backend = "  " + backend + "  "
		}
		label := ink.Cursor().Render("+") + " " + ink.Title().Render("new chat") + "  " + backend
		if on {
			// Launching hands the terminal over — that should not surprise.
			label += ink.Faint().Render("  ←/→ backend · enter launch")
		}
		return row(t, on, width, clip(label, width-2))
	}
	if r.excerpt != nil {
		const indent = 2 + 2 + whenWidth + 1 // under the badge
		room := width - indent
		return strings.Repeat(" ", indent) + clip(inkMatch(ink, around(*r.excerpt, room)), room)
	}
	if r.isHeader {
		line := "  " + t.Dim.Render(r.heading)
		if r.count > 1 {
			line += t.Faint.Render(fmt.Sprintf(" · %d", r.count))
		}
		if r.cost >= 0.01 {
			line = pad(line, width-costWidth) + t.Faint.Render(money(r.cost))
		}
		return line
	}

	sess := r.session
	title := sess.Title
	if title == "" {
		title = ink.Faint().Render("(untitled)")
	} else if len(r.match) > 0 {
		title = highlightMatch(ink, title, r.match)
	}

	star := " "
	if meta := s.cache.Meta[session.Key(sess)]; meta != nil {
		switch {
		case meta.Pinned:
			star = ink.Warn().Render("★")
		case meta.ForkedFrom != "":
			star = ink.Dim().Render("⑂")
		}
		for _, tag := range meta.Tags {
			title += ink.Dim().Render(" #" + tag)
		}
	}

	when := relTimeFrom(sess.LastActiveAt, s.now())
	if l, running := s.live[session.Key(sess)]; running {
		star = liveMark(ink, l.State)
		if r.active {
			when = live.Ago(l, s.now())
			title = liveSays(ink, l) + title
		}
	}
	if r.clock && !sess.LastActiveAt.IsZero() {
		when = sess.LastActiveAt.Local().Format("15:04")
	}

	cols := sessionColumns(width)
	project := s.projectOf(sess.Cwd)
	head := star + " " + ink.Dim().Render(pad(when, whenWidth)) + " " + ink.CLIBadge(sess.CLI) + " "
	if cols.project > 0 {
		head += pad(ink.Dim().Render(clip(project, cols.project)), cols.project) + " "
	} else if project != "" {
		title = ink.Faint().Render(clip(project, projectWidth)+" · ") + title
	}
	head += optionalCell(ink, sess.Branch, cols.branch)

	// Numbers sit on the right edge, where their digits line up, and the title
	// is the part that wants the slack.
	tail := ""
	if cols.model > 0 {
		tail = " " + optionalCell(ink, adapter.ShortModel(sess.Model), cols.model)
	}
	if cols.msgs > 0 {
		count := ""
		if sess.MessageCount > 0 {
			count = fmt.Sprint(sess.MessageCount)
		}
		tail += ink.Faint().Render(fmt.Sprintf("%*s", cols.msgs, count))
	}
	tail += s.costCell(ink, sess)

	inner := width - 2
	body := clip(title, max(1, inner-ansi.StringWidth(head)-ansi.StringWidth(tail)))
	line := head + body
	if strings.TrimSpace(ansi.Strip(tail)) != "" {
		line = pad(line, inner-ansi.StringWidth(tail)) + tail
	}
	return row(t, on, width, line)
}

// matchBlock is the excerpt under a search hit's row at full length, for the
// preview pane: the row cuts it to one line.
func (s *sessionsScreen) matchBlock(sess adapter.Session, width int) []string {
	hit, ok := s.contentHits[session.Key(sess)]
	if !ok || hit.snippet.Empty() {
		return nil
	}
	text := s.t.Faint.Render("matched") + "  " + inkMatch(s.t.Ink(false), hit.snippet)
	return strings.Split(flow(text, width), "\n")
}

// around cuts an excerpt to width with its first match in view.
func around(m search.Match, width int) search.Match {
	text := []rune(m.Text)
	if len(text) <= width || len(m.Spans) == 0 {
		return m
	}
	first := slices.MinFunc(m.Spans, func(a, b [2]int) int { return a[0] - b[0] })
	from := max(0, min(first[0]-width/3, len(text)-width))
	if from > 0 {
		text[from] = '…'
	}
	cut := search.Match{Text: string(text[from:])}
	for _, sp := range m.Spans {
		if sp[0] > from || from == 0 {
			cut.Spans = append(cut.Spans, [2]int{sp[0] - from, sp[1] - from})
		}
	}
	return cut
}

// inkMatch styles an excerpt's matched spans.
func inkMatch(ink rowInk, m search.Match) string {
	runes := []rune(m.Text)
	// Spans are sorted so the slices below can be walked in one pass.
	spans := append([][2]int(nil), m.Spans...)
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })

	var b strings.Builder
	at := 0
	for _, sp := range spans {
		if sp[0] < at || sp[1] > len(runes) {
			continue // overlapping or stale after flattening
		}
		b.WriteString(ink.Faint().Render(string(runes[at:sp[0]])))
		b.WriteString(ink.Match().Render(string(runes[sp[0]:sp[1]])))
		at = sp[1]
	}
	b.WriteString(ink.Faint().Render(string(runes[at:])))
	return b.String()
}

// columnSet says which optional columns fit. A zero means the column is absent
// entirely.
//
// The budget is measured against the list pane, not the terminal: on a wide
// terminal the pane is half of it, and a column added on the strength of the
// terminal's width crushes the titles in a pane a third that size.
//
// They are spent in the order they tell sessions apart: the project, how long
// the conversation is, then the model. The branch comes last — most sessions
// record none, and most that do say main. Nothing here is lost when its column
// is: the preview header and the reader carry all of it, and the filter box
// matches it.
type columnSet struct{ project, msgs, model, branch int }

const (
	// whenWidth fits "14:32".
	whenWidth = 5
	// rowChrome is the gutter, star, time, badge and cost cells.
	rowChrome = 2 + 2 + whenWidth + 1 + badgeWidth + 1 + costWidth
	// titleFloor is the room a title needs to stay worth reading.
	titleFloor = 30
	// projectWidth fits most names; the rest are clipped.
	projectWidth = 10
)

func sessionColumns(paneWidth int) columnSet {
	spare := paneWidth - rowChrome - titleFloor
	var c columnSet
	take := func(width, gap int) int {
		if spare < width+gap {
			spare = 0 // a later column must not jump the queue
			return 0
		}
		spare -= width + gap
		return width
	}
	c.project = take(projectWidth, 1)
	c.msgs = take(5, 0)
	c.model = take(14, 2)
	c.branch = take(12, 1)
	return c
}

// optionalCell renders a fixed-width cell, blank when there is nothing
// recorded. Blank rather than a placeholder: a session whose CLI records no
// branch is not a session on no branch, and the title column must not shift
// between rows.
func optionalCell(ink rowInk, value string, width int) string {
	if width == 0 {
		return ""
	}
	if value == "" {
		return strings.Repeat(" ", width+1)
	}
	return pad(clip(ink.Dim().Render(value), width), width) + " "
}

// costWidth fits " $9999.99". The column only appears once prices have loaded,
// so the first paint is not held up by a usage scan.
const costWidth = 9

// costCell renders what a session spent, right-aligned in its column. A
// session with no attributable usage gets blank space rather than $0.00 — a
// CLI that keeps no local token counts is not a free CLI, and saying so would
// be a lie in the same column that is true for the others.
func (s *sessionsScreen) costCell(ink rowInk, sess adapter.Session) string {
	if s.costs == nil {
		return ""
	}
	cost, ok := s.costs[session.Key(sess)]
	if !ok {
		return strings.Repeat(" ", costWidth)
	}
	return ink.Dim().Render(money(cost))
}

// money right-aligns an amount in the cost column.
func money(v float64) string { return fmt.Sprintf("%*s", costWidth, fmt.Sprintf("$%.2f", v)) }

// relTime formats how long ago t was as a compact string, measured from time.Now().
func relTime(t time.Time) string {
	return relTimeFrom(t, time.Now())
}

// relTimeFrom is the explicit-clock variant. The TUI keeps a single
// clock reference per screen; passing it in here keeps the formatter
// pure and testable.
func relTimeFrom(t time.Time, now time.Time) string {
	if t.IsZero() {
		return " —"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return fmt.Sprintf("%dy", int(d.Hours()/24/365))
}

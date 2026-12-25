// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// newSpinner is the one animation in the UI: a busy indicator that makes a
// background scan visibly alive instead of a frozen word.
func newSpinner(t *Theme) spinner.Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = t.Dim
	return s
}

// newTextInput builds the shared single-line input used for filters and
// search boxes.
func newTextInput(t *Theme, placeholder string) textinput.Model {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.Prompt = ""
	ti.PlaceholderStyle = t.Faint
	ti.TextStyle = t.Text
	ti.CharLimit = 256
	return ti
}

// listWindowOffset computes the visible slice of a list given a cursor, total
// items, row budget, and previous window offset. It ensures the cursor moves
// freely within the visible window and only scrolls when hitting the lookahead
// padding at the boundaries.
func listWindowOffset(cursor, total, rows, offset int) (start, end int) {
	if rows <= 0 || total == 0 {
		return 0, 0
	}
	if total <= rows {
		return 0, total
	}
	pad := min(2, max(0, (rows-1)/2))
	start = offset
	if start > total-rows {
		start = total - rows
	}
	if start < 0 {
		start = 0
	}
	if cursor < start+pad {
		start = cursor - pad
	}
	if cursor >= start+rows-pad {
		start = cursor - rows + 1 + pad
	}
	if start > total-rows {
		start = total - rows
	}
	if start < 0 {
		start = 0
	}
	return start, start + rows
}

// listWindow computes the visible slice of a list for a cursor and a row
// budget, keeping the cursor on screen with a little context around it.
func listWindow(cursor, total, rows int) (start, end int) {
	return listWindowOffset(cursor, total, rows, 0)
}

// row renders one list line with the cursor gutter. The selected row gets a
// bar the full width of its pane, so the eye finds it without hunting for the
// chevron; the chevron stays because it is all a monochrome terminal has.
//
// content must be plain text when selected — see rowInk.
func row(t *Theme, selected bool, width int, content string) string {
	if selected {
		return t.Cursor.Render("❯ ") +
			t.Highlight.Width(max(0, width-2)).Render(content)
	}
	return "  " + content
}

// segments renders a one-line segmented control: the active label accented and
// underlined, the rest dim. Underlining is a text attribute, so the active
// segment reads as selected without spending a row on a rule.
//
// numbered prefixes each label with the key that jumps to it, which is what
// makes the top-level screen switcher self-documenting.
func segments(t *Theme, labels []string, active int, numbered bool) string {
	parts := make([]string, 0, len(labels))
	for i, label := range labels {
		n, style := "", t.Dim
		if numbered {
			n = fmt.Sprintf("%d ", i+1)
		}
		if i == active {
			style = t.TabActive
		}
		parts = append(parts, t.Faint.Render(n)+style.Render(label))
	}
	return strings.Join(parts, "   ")
}

// pad right-pads to width, measuring display cells so styled or wide-rune
// text still lines up.
func pad(s string, width int) string {
	w := ansi.StringWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// clip truncates to width by display cells, preserving styling.
func clip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= width {
		return s
	}
	return ansi.Truncate(s, width, "…")
}

// wrapped lays text out in width: lead before the first line, blanks under it.
func wrapped(style lipgloss.Style, lead, text string, width int) string {
	indent := ansi.StringWidth(lead)
	lines := strings.Split(flow(text, width-indent), "\n")
	for i, l := range lines {
		lines[i] = style.Render(lead + l)
		lead = strings.Repeat(" ", indent)
	}
	return strings.Join(lines, "\n")
}

// clipLines ends every over-wide line with …: bubbletea cuts them without a sign.
func clipLines(s string, width int) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = clip(l, width)
	}
	return strings.Join(lines, "\n")
}

// setInputWidth fits a text input to width cells with its cursor in view.
func setInputWidth(in *textinput.Model, width int) {
	pos := in.Position()
	in.Width = width
	in.CursorEnd() // it lays out anew only when the cursor leaves the part on show
	in.SetCursor(pos)
}

// header renders the screen switcher, each tab carrying the number key that
// reaches it, and the sync note against the right edge.
// A dot stands at the loop tab while a loop runs.
func header(t *Theme, active ScreenID, note string, looping bool, width int) string {
	labels := make([]string, 0, screenCount)
	for id := ScreenID(0); id < screenCount; id++ {
		labels = append(labels, id.Title())
	}
	line := t.Title.Render("swrm") + "   " + segments(t, labels, int(active), true)
	if looping {
		line += " " + t.Good.Render("●")
	}
	if note == "" {
		return line
	}
	// The note arrives pre-styled — the sync glyph carries its own color.
	return pad(line, width-ansi.StringWidth(note)-3) + "   " + note
}

// statusBar is the bottom line: state on the left, keys on the right, elided
// when the terminal is too narrow to hold both.
func statusBar(width int, left, right string) string {
	// A note can carry a multi-line command; the bar must stay one line.
	left = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(left)
	lw, rw := ansi.StringWidth(left), ansi.StringWidth(right)
	if lw+rw+2 > width {
		if lw > 0 {
			return clip(left, width)
		}
		return clip(right, width)
	}
	return left + strings.Repeat(" ", width-lw-rw) + right
}

// hintParts renders bindings as "k move", "enter open", skipping any the
// screen has disabled.
func hintParts(t *Theme, bindings []key.Binding) []string {
	parts := make([]string, 0, len(bindings))
	for _, b := range bindings {
		if !b.Enabled() {
			continue
		}
		h := b.Help()
		if h.Key == "" && h.Desc == "" {
			continue
		}
		parts = append(parts, h.Key+" "+t.Faint.Render(h.Desc))
	}
	return parts
}

// hintLine renders the footer's right-hand side: the screen's own hints
// followed by the navigation cluster. When the line doesn't fit, screen hints
// are dropped from the right rather than the whole line being clipped — a
// half-word is unreadable, and the nav keys are the ones worth keeping.
func hintLine(t *Theme, screen, nav []key.Binding, budget int) string {
	sep := t.Faint.Render(" · ")
	tail := strings.Join(hintParts(t, nav), sep)
	parts := hintParts(t, screen)
	for len(parts) > 0 {
		line := strings.Join(parts, sep)
		if tail != "" {
			line += sep + tail
		}
		if ansi.StringWidth(line) <= budget {
			return line
		}
		parts = parts[:len(parts)-1]
	}
	return tail
}

var (
	scrollUp     = key.NewBinding(key.WithKeys("up", "k"))
	scrollDown   = key.NewBinding(key.WithKeys("down", "j"))
	scrollPgUp   = key.NewBinding(key.WithKeys("pgup"))
	scrollPgDown = key.NewBinding(key.WithKeys("pgdown"))
)

// scroller pages a body taller than its frame. It holds only the offset: the
// body is laid out from state on every paint, so View stays pure.
// hint names the keys that scroll it where they are not ↑/↓.
type scroller struct {
	offset int
	hint   string
}

// scroll applies a scroll key over a body of total lines shown in height rows,
// reporting whether msg was one. The offset never runs past the end.
func (sc *scroller) scroll(msg tea.KeyMsg, total, height int) bool {
	switch {
	case key.Matches(msg, scrollUp):
		sc.by(-1, total, height)
	case key.Matches(msg, scrollDown):
		sc.by(1, total, height)
	case key.Matches(msg, scrollPgUp):
		sc.by(-max(1, height), total, height)
	case key.Matches(msg, scrollPgDown):
		sc.by(max(1, height), total, height)
	default:
		return false
	}
	return true
}

func (sc *scroller) by(delta, total, height int) {
	sc.offset = min(max(0, sc.offset+delta), max(0, total-max(1, height)))
}

// wheelStep is how many lines a mouse event scrolls, 0 unless it is the wheel.
func wheelStep(msg tea.MouseMsg) int {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return -3
	case tea.MouseButtonWheelDown:
		return 3
	}
	return 0
}

// window is the part of body that fits height rows from the offset, its last
// row saying how much is left below.
func (sc scroller) window(t *Theme, body string, height int) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	height = max(1, height)
	if len(lines) <= height {
		return strings.Join(lines, "\n")
	}
	off := min(max(0, sc.offset), len(lines)-height)
	if off+height >= len(lines) {
		return strings.Join(lines[off:], "\n")
	}
	shown := lines[off : off+height-1]
	more := t.Faint.Render(fmt.Sprintf("  ↓ %d more · %s scroll", len(lines)-off-len(shown), cmp.Or(sc.hint, "↑/↓")))
	return strings.Join(append(slices.Clone(shown), more), "\n")
}

// lineCount is how many rows body takes once window trims it.
func lineCount(body string) int {
	return strings.Count(strings.TrimRight(body, "\n"), "\n") + 1
}

// minSplit is the terminal width a detail pane appears at.
const minSplit = 100

// listPane is the list's share of a split screen.
func listPane(width int) int { return width * 48 / 100 }

// twoPane lays a list and a detail pane side by side, falling back to the
// list alone on narrow terminals or when there's nothing to show on the right.
func twoPane(t *Theme, width, height int, left, right string) string {
	height = max(0, height)
	if width < minSplit || strings.TrimSpace(right) == "" {
		return left
	}
	lw := listPane(width)
	rw := width - lw - 3
	// The divider must be a column, not a single cell: JoinHorizontal aligns
	// a one-line separator against the top row and leaves the rest bare.
	divider := strings.TrimRight(strings.Repeat(" │ \n", height), "\n")
	return lipgloss.JoinHorizontal(lipgloss.Top,
		lipgloss.NewStyle().Width(lw).MaxHeight(height).Render(left),
		t.Rule.Render(divider),
		lipgloss.NewStyle().Width(rw).MaxHeight(height).Render(right),
	)
}

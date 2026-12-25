// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// openHelp shows the key reference, the reader's keys first when it is what is
// open.
func (r *root) openHelp(reader bool) {
	r.showHelp, r.helpReader = true, reader
	r.sizeHelp()
	r.help.SetContent(r.helpBody())
	r.help.GotoTop()
}

// updateHelp scrolls the overlay and closes it on the keys that mean "done".
func (r *root) updateHelp(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q", "?", "enter", " ":
		r.showHelp = false
		return nil
	}
	var cmd tea.Cmd
	r.help, cmd = r.help.Update(msg)
	return cmd
}

// sizeHelp fits the overlay to the terminal, less its title, blank line and
// footer.
func (r *root) sizeHelp() {
	r.help.Width, r.help.Height = r.width, max(1, r.height-3)
}

// viewHelp frames the scrollable key reference.
func (r *root) viewHelp() string {
	t := r.theme
	tail := "esc close"
	if r.help.TotalLineCount() > r.help.Height {
		tail = "↑/↓ scroll · esc close"
	}
	return t.Title.Render("swrm — keys") + "\n\n" +
		r.help.View() + "\n" +
		t.Faint.Render(tail)
}

// keyLines is one help line per enabled binding.
func keyLines(t *Theme, keys []key.Binding) string {
	var b strings.Builder
	for _, bind := range keys {
		if bind.Enabled() {
			h := bind.Help()
			fmt.Fprintf(&b, "  %-13s %s\n", h.Key, t.Dim.Render(h.Desc))
		}
	}
	return b.String()
}

// helpBody lays the key reference out in two columns, navigation first, to keep it short;
// the viewport scrolls the rest.
func (r *root) helpBody() string {
	t := r.theme

	var nav strings.Builder
	nav.WriteString(t.Title.Render("navigation") + "\n")
	for _, l := range [][2]string{
		{"tab / shift+tab", "next / prev screen"},
		{"1-5", "jump to a screen"},
		{"ctrl+←/→", "cycle screens — works while typing"},
		{"←/→ or h/l", "move between tabs inside a screen"},
		{"↑/↓ or k/j", "move in a list"},
		{"enter / esc", "act / back out"},
		{"?", "this help"},
		{"q / ctrl+c", "quit"},
	} {
		fmt.Fprintf(&nav, "  %-16s %s\n", l[0], t.Dim.Render(l[1]))
	}

	sections := make([]string, 0, screenCount+2)
	sections = append(sections, nav.String())
	for id := ScreenID(0); id < screenCount; id++ {
		var b strings.Builder
		b.WriteString(t.Title.Render(id.Title()) + "\n")
		keys := r.screens[id].Keys()
		// The footer shows what works now; the reference lists everything.
		if full, ok := r.screens[id].(interface{ helpKeys() []key.Binding }); ok {
			keys = full.helpKeys()
		}
		sections = append(sections, b.String()+keyLines(t, keys))
		if sub, ok := r.screens[id].(interface {
			subHelp() (string, []key.Binding)
		}); ok {
			title, keys := sub.subHelp()
			sections = append(sections, t.Title.Render(title)+"\n"+keyLines(t, keys))
		}
	}

	// The reader is a modal inside sessions, so its bindings are absent from
	// every screen's Keys() until it is open. Listing them here is how v gets
	// discovered by someone who has not opened it yet.
	var read strings.Builder
	read.WriteString(t.Title.Render("reader (v on a session)") + "\n")
	for _, l := range [][2]string{
		{"↑/↓ or k/j", "scroll"},
		{"pgup/pgdn", "page"},
		{"ctrl+u/ctrl+d", "half page"},
		{"{ / }", "previous / next prompt of yours"},
		{"[ / ]", "previous / next message"},
		{"/ then n/N", "find as you type, next/prev"},
		{"space", "show more of what the cursor is on"},
		{"t", "detail: normal, full, brief"},
		{"b", "prompt list on/off (wide terminals)"},
		{"m", "markdown on/off"},
		{"r", "reload (a live session follows by itself)"},
		{"J / K", "next / previous session"},
		{"y", "copy the message to the clipboard"},
		{"f / c", "fork at message / continue elsewhere"},
		{"e / enter", "export markdown / resume"},
		{"click", "go to a prompt or message, open a call"},
	} {
		fmt.Fprintf(&read, "  %-15s %s\n", l[0], t.Dim.Render(l[1]))
	}
	if r.helpReader {
		sections = slices.Insert(sections, 0, read.String())
	} else {
		sections = append(sections, read.String())
	}

	var cli strings.Builder
	cli.WriteString(t.Title.Render("cli") + "\n")
	for _, l := range [][2]string{
		{"swrm -", "resume the most recent session"},
		{"swrm <cli>@<name>", "start as a profile"},
		{"swrm sync", "sync the store with every CLI"},
		{"swrm loop", "repeat a prompt in several agents"},
		{"swrm doctor", "health check"},
		{"swrm alias", "add the short `s` alias"},
	} {
		fmt.Fprintf(&cli, "  %-18s %s\n", l[0], t.Dim.Render(l[1]))
	}
	sections = append(sections, cli.String())

	// Split into two columns, filling the left one first.
	half := (len(sections) + 1) / 2
	leftWidth := r.width/2 - 2
	left := lipgloss.NewStyle().Width(leftWidth).Render(strings.Join(sections[:half], "\n"))
	right := lipgloss.NewStyle().Width(r.width - leftWidth).Render(strings.Join(sections[half:], "\n"))

	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

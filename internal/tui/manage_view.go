// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func (m *manageScreen) View(f Frame) string {
	t := f.T
	var b strings.Builder

	tabs := make([]string, 0, manageTabCount)
	for tab := manageTab(0); tab < manageTabCount; tab++ {
		n := len(m.items[tab])
		if tab == tabCLIs {
			n = m.clis.installed()
		}
		tabs = append(tabs, fmt.Sprintf("%s %d", tab, n))
	}
	strip := segments(t, tabs, int(m.tab), false)
	if ansi.StringWidth(strip)+2 > f.Width {
		// Counts go first on a narrow terminal; a wrapped strip breaks the frame.
		for tab := range tabs {
			tabs[tab] = manageTab(tab).String()
		}
		strip = clip(segments(t, tabs, int(m.tab), false), max(1, f.Width-2))
	}
	b.WriteString("  " + strip + "\n\n")

	// A form takes the item list's place, below the tab strip: the screen never
	// outgrows its frame and the tab context stays visible.
	if m.form != nil {
		return b.String() + m.form.View(f.Width)
	}
	if m.tab == tabCLIs {
		return b.String() + m.clis.View(Frame{Width: f.Width, Height: max(1, f.Height-2), T: t})
	}

	items := m.items[m.tab]
	isWide := f.Width >= 100

	if isWide {
		listWidth := listPane(f.Width)
		rightWidth := f.Width - listWidth - 3
		rows := max(3, f.Height-3)

		var leftLines []string
		if len(items) == 0 {
			if m.loading {
				leftLines = append(leftLines, t.Faint.Render("  loading…"))
			} else {
				leftLines = append(leftLines, wrapped(t.Faint, "  ", m.tab.emptyHint(), listWidth))
			}
		} else {
			start, end := listWindow(m.cursor, len(items), rows)
			nameCol := max(10, listWidth-10)
			for i := start; i < end; i++ {
				it := items[i]
				selected := i == m.cursor
				ink := t.Ink(selected)
				var mark string
				if m.tab.toggleable() {
					if it.enabled {
						mark = ink.Good().Render("[x]")
					} else {
						mark = ink.Faint().Render("[ ]")
					}
				} else {
					mark = ink.Faint().Render(" · ")
				}
				content := fmt.Sprintf("%s %s", mark, pad(clip(it.name, nameCol), nameCol))
				leftLines = append(leftLines, row(t, selected, listWidth, content))
			}
		}
		leftPane := strings.Join(leftLines, "\n")
		rightPane := m.detailView(t, rightWidth, rows)
		if foot := m.syncFooter(t, rightWidth); len(foot) > 0 && !strings.Contains(rightPane, "SYNC REPORT") {
			lines := strings.Split(rightPane, "\n")
			keep := max(0, rows-len(foot)-1)
			if len(lines) > keep {
				lines = lines[:keep]
			}
			for len(lines) < keep {
				lines = append(lines, "")
			}
			rightPane = strings.Join(append(append(lines, ""), foot...), "\n")
		}
		b.WriteString(twoPane(t, f.Width, rows, leftPane, rightPane))
		return strings.TrimRight(b.String(), "\n")
	}

	// Narrow layout (< 100 cols): single pane with dynamic budgeting and non-overflowing banner
	var footerLines []string
	if len(m.pending) > 0 {
		footerLines = append(footerLines, t.Warn.Render(fmt.Sprintf(
			"  ● %d item(s) in CLIs not in store — press a to adopt", len(m.pending))))
	}
	for _, l := range m.syncFooter(t, f.Width-2) {
		footerLines = append(footerLines, "  "+l)
	}
	footerHeight := 0
	if len(footerLines) > 0 {
		footerHeight = len(footerLines) + 1
	}

	rows := max(3, f.Height-3-footerHeight)
	if len(items) == 0 {
		if m.loading {
			b.WriteString(t.Faint.Render("  loading…"))
		} else {
			b.WriteString(wrapped(t.Faint, "  ", m.tab.emptyHint(), f.Width))
		}
	} else {
		start, end := listWindow(m.cursor, len(items), rows)
		nameCol := min(28, max(14, f.Width/3))
		detailCol := max(10, f.Width-nameCol-10)
		for i := start; i < end; i++ {
			it := items[i]
			selected := i == m.cursor
			ink := t.Ink(selected)
			var mark string
			if m.tab.toggleable() {
				if it.enabled {
					mark = ink.Good().Render("[x]")
				} else {
					mark = ink.Faint().Render("[ ]")
				}
			} else {
				mark = ink.Faint().Render(" · ")
			}
			content := fmt.Sprintf("%s %s %s", mark, pad(clip(it.name, nameCol), nameCol),
				ink.Dim().Render(clip(it.detail, detailCol)))
			b.WriteString(row(t, selected, f.Width, content) + "\n")
		}
	}

	if len(footerLines) > 0 {
		b.WriteString("\n" + strings.Join(footerLines, "\n") + "\n")
	}

	return strings.TrimRight(b.String(), "\n")
}

func (m *manageScreen) detailView(t *Theme, width, height int) string {
	items := m.items[m.tab]
	if len(items) == 0 || m.cursor < 0 || m.cursor >= len(items) {
		if len(m.pending) > 0 {
			var b strings.Builder
			b.WriteString(t.Warn.Render("UNADOPTED ITEMS IN CLIs") + "\n\n")
			b.WriteString(t.Dim.Render("These items exist in vendor CLIs but not in swrm's canonical store:") + "\n\n")
			for _, it := range m.pending {
				fmt.Fprintf(&b, "  %-6s %s (%s)\n", t.TabActive.Render(it.Kind), it.Name, t.Dim.Render(it.Where()))
			}
			b.WriteString("\n" + t.Faint.Render("press a to adopt them into the store and sync across all CLIs."))
			return b.String()
		}
		if len(m.syncLog) > 0 {
			var b strings.Builder
			b.WriteString(t.Title.Render("SYNC REPORT") + "\n\n")
			for _, l := range m.syncLog {
				b.WriteString(t.Dim.Render("  "+l) + "\n")
			}
			return b.String()
		}
		return ""
	}

	it := items[m.cursor]
	var b strings.Builder
	wrapStyle := lipgloss.NewStyle().Width(max(10, width-2))

	switch m.tab {
	case tabSkills:
		b.WriteString(t.Title.Render("SKILL: "+it.name) + "\n\n")
		if it.enabled {
			b.WriteString(t.Good.Render("● enabled in manifest") + "   " + t.Faint.Render("[space] toggle") + "\n\n")
		} else {
			b.WriteString(t.Dim.Render("○ disabled in manifest") + "   " + t.Faint.Render("[space] toggle") + "\n\n")
		}
		if it.description != "" {
			b.WriteString(t.Dim.Render("Trigger / Description:") + "\n")
			b.WriteString(wrapStyle.Render(it.description) + "\n\n")
		}
		if it.path != "" {
			b.WriteString(t.Faint.Render("Path: "+it.path) + "\n\n")
		}

	case tabMCP:
		b.WriteString(t.Title.Render("MCP SERVER: "+it.name) + "\n\n")
		if it.enabled {
			b.WriteString(t.Good.Render("● enabled in manifest") + "   " + t.Faint.Render("[space] toggle") + "\n\n")
		} else {
			b.WriteString(t.Dim.Render("○ disabled in manifest") + "   " + t.Faint.Render("[space] toggle") + "\n\n")
		}
		if it.mcpDef != nil {
			d := it.mcpDef
			if d.URL != "" {
				b.WriteString(t.Dim.Render("Remote URL:") + "\n  " + d.URL + "\n\n")
			} else {
				cmdStr := d.Command
				if len(d.Args) > 0 {
					cmdStr += " " + strings.Join(d.Args, " ")
				}
				b.WriteString(t.Dim.Render("Command:") + "\n  " + cmdStr + "\n\n")
			}
			if len(d.Env) > 0 {
				b.WriteString(t.Dim.Render("Environment variables required:") + "\n")
				for _, e := range d.Env {
					fmt.Fprintf(&b, "  • %s\n", e)
				}
				b.WriteString(t.Faint.Render("  (read from shell at sync time, values never stored)") + "\n\n")
			}
		}

	case tabHooks:
		b.WriteString(t.Title.Render("GUARD RULE: "+it.name) + "\n\n")
		if it.hookRule != nil {
			r := it.hookRule
			decStyle := t.Good
			switch r.Decision {
			case "deny":
				decStyle = t.Err
			case "ask":
				decStyle = t.Warn
			}
			b.WriteString(t.Dim.Render("Decision: ") + decStyle.Render(strings.ToUpper(string(r.Decision))) + "\n\n")
			b.WriteString(t.Dim.Render("Command match patterns:") + "\n")
			for _, pat := range r.Match {
				fmt.Fprintf(&b, "  • %s\n", pat)
			}
			b.WriteString("\n" + t.Faint.Render("Intercepts tool executions before vendor CLI runs them.") + "\n\n")
		}

	case tabCommands, tabAgents, tabPlugins:
		title := map[manageTab]string{tabCommands: "COMMAND: ", tabAgents: "AGENT: ", tabPlugins: "PLUGIN: "}[m.tab]
		b.WriteString(t.Title.Render(title+it.name) + "\n\n")
		if it.enabled {
			b.WriteString(t.Good.Render("● enabled in manifest") + "   " + t.Faint.Render("[space] toggle") + "\n\n")
		} else {
			b.WriteString(t.Dim.Render("○ disabled in manifest") + "   " + t.Faint.Render("[space] toggle") + "\n\n")
		}
		if it.description != "" {
			b.WriteString(wrapStyle.Render(it.description) + "\n\n")
		}
		if it.path != "" {
			b.WriteString(t.Faint.Render("Path: "+it.path) + "\n\n")
		}
		if m.tab == tabPlugins {
			b.WriteString(t.Faint.Render("Its skills, commands, agents, MCP servers and hooks reach every CLI that does not load it itself.") + "\n\n")
		}

	case tabMemory:
		b.WriteString(t.Title.Render("MEMORY TOPIC: "+it.name) + "\n\n")
		if it.description != "" {
			b.WriteString(wrapStyle.Render(it.description) + "\n\n")
		}
		if it.path != "" {
			b.WriteString(t.Faint.Render("Path: "+it.path) + "\n\n")
			if it.preview != "" {
				b.WriteString(wrapStyle.Render(it.preview) + "\n\n")
			}
		}
	}

	if len(m.pending) > 0 {
		b.WriteString(t.Warn.Render(fmt.Sprintf("● %d unadopted items in CLIs (press 'a' to adopt)", len(m.pending))))
	}
	return b.String()
}

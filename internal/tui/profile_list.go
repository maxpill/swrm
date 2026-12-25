// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
)

// profileList is every CLI with its profiles under it, drawn the same on the
// clis screen and in the @ picker. The cursor rests on profiles, and on the
// heading of a CLI that has none to show.
type profileList struct {
	clis   []account.CLIStatus
	rows   []profileRow
	cursor int
	// asking holds the profiles whose CLI has not said yet who is signed in.
	asking map[string]bool
}

// profileRow points into clis; a heading has no profile (-1).
type profileRow struct{ cli, profile int }

// set replaces what is listed, keeping the selected profile selected.
func (l *profileList) set(clis []account.CLIStatus) {
	keep := l.target()
	l.clis, l.rows = clis, nil
	for i, c := range clis {
		l.rows = append(l.rows, profileRow{i, -1})
		for j, p := range c.Profiles {
			if c.Detection.Installed || len(c.Profiles) > 1 || !p.IsStandard {
				l.rows = append(l.rows, profileRow{i, j})
			}
		}
	}
	l.cursor = clampIndex(l.cursor, len(l.rows))
	if !l.selectTarget(keep) && !l.selectable(l.cursor) {
		l.move(1)
	}
}

// selectable is false for the heading of a CLI that has profiles under it.
func (l *profileList) selectable(i int) bool {
	if i < 0 || i >= len(l.rows) {
		return false
	}
	return l.rows[i].profile >= 0 || i+1 == len(l.rows) || l.rows[i+1].profile < 0
}

// selected is the row under the cursor; p is nil on a heading and both are nil
// on an empty list.
func (l *profileList) selected() (c *account.CLIStatus, p *account.Status) {
	if l.cursor < 0 || l.cursor >= len(l.rows) {
		return nil, nil
	}
	return l.at(l.rows[l.cursor])
}

func (l *profileList) at(r profileRow) (c *account.CLIStatus, p *account.Status) {
	c = &l.clis[r.cli]
	if r.profile >= 0 {
		p = &c.Profiles[r.profile]
	}
	return c, p
}

// target names the selected row: claude@work, or cursor for a heading.
func (l *profileList) target() string { return rowTarget(l.selected()) }

func rowTarget(c *account.CLIStatus, p *account.Status) string {
	switch {
	case p != nil:
		return p.Target()
	case c != nil:
		return c.ID
	}
	return ""
}

func (l *profileList) selectTarget(target string) bool {
	i := slices.IndexFunc(l.rows, func(r profileRow) bool { return rowTarget(l.at(r)) == target })
	if !l.selectable(i) {
		return false
	}
	l.cursor = i
	return true
}

// find is the profile called target.
func (l *profileList) find(target string) *account.Status {
	for i := range l.clis {
		for j := range l.clis[i].Profiles {
			if p := &l.clis[i].Profiles[j]; p.Target() == target {
				return p
			}
		}
	}
	return nil
}

// move steps over delta selectable rows, stopping at the ends.
func (l *profileList) move(delta int) {
	step := 1
	if delta < 0 {
		step = -1
	}
	for range delta * step {
		i := l.cursor + step
		for i >= 0 && i < len(l.rows) && !l.selectable(i) {
			i += step
		}
		if i < 0 || i >= len(l.rows) {
			return
		}
		l.cursor = i
	}
}

// setDefault marks name as the profile cli starts as.
func (l *profileList) setDefault(cli, name string) {
	for i := range l.clis {
		for j := range l.clis[i].Profiles {
			if p := &l.clis[i].Profiles[j]; p.CLI == cli {
				p.Default = p.Name == name
			}
		}
	}
}

// profileCols are the column widths the list's rows share.
type profileCols struct{ name, who, plan, limit int }

const (
	// profileMarks is the default star, the bound-folder mark and a blank.
	profileMarks = 3
	colGap       = 2
	// emailWidth is the room an account keeps before the plan's name goes.
	emailWidth = 32
)

// columns fits the rows to width: the name and the limit always show, then the
// account, then the plan's name.
func (l *profileList) columns(width int, now time.Time) profileCols {
	c, short := profileCols{name: 8}, 0
	for _, r := range l.rows {
		_, p := l.at(r)
		if p == nil {
			continue
		}
		c.name = max(c.name, ansi.StringWidth(nameCell(p)))
		c.who = max(c.who, ansi.StringWidth(l.who(p)))
		c.plan = max(c.plan, ansi.StringWidth(onOneLine(p.Login.Plan)))
		short = max(short, ansi.StringWidth(limitCell(p, now, 0)))
	}
	c.name = min(c.name, 20)
	rest := width - 2 - profileMarks - c.name - colGap
	if c.plan > 0 {
		c.plan += colGap
	}
	if min(c.who, emailWidth)+colGap+c.plan+short > rest {
		c.plan = 0
	}
	c.who = max(0, min(c.who, rest-short-colGap-c.plan))
	c.limit = rest - c.who - colGap - c.plan
	c.plan = max(0, c.plan-colGap)
	return c
}

// nameCell is the profile's name, with a sign when something is wrong with it.
func nameCell(p *account.Status) string {
	if len(p.Warnings()) > 0 {
		return p.Name + " !"
	}
	return p.Name
}

func (l *profileList) who(p *account.Status) string {
	who := onOneLine(p.Who())
	switch {
	case who != "":
		return who
	case l.asking[p.Target()]:
		return "asking…"
	case p.Unknown != "":
		return "unknown"
	}
	return ""
}

// limitCell says as much about the plan as width holds, a part at a time.
func limitCell(p *account.Status, now time.Time, width int) string {
	parts := strings.Split(p.Limit(now), " · ")
	out := onOneLine(parts[0])
	for _, part := range parts[1:] {
		longer := out + " · " + onOneLine(part)
		if ansi.StringWidth(longer) > width {
			break
		}
		out = longer
	}
	return out
}

// view draws the part of the list around the cursor that fits rows.
func (l *profileList) view(t *Theme, width, rows int, now time.Time) string {
	cols := l.columns(width, now)
	start, end := listWindow(l.cursor, len(l.rows), rows)
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		selected := i == l.cursor
		c, p := l.at(l.rows[i])
		content := ""
		if p == nil {
			content = cliHeading(t.Ink(selected), c)
		} else {
			content = l.profileLine(t.Ink(selected), p, cols, now)
		}
		lines = append(lines, row(t, selected, width, clip(content, width-2)))
	}
	return strings.Join(lines, "\n")
}

func cliHeading(ink rowInk, c *account.CLIStatus) string {
	state := "not installed"
	if c.Detection.Installed {
		state = adapter.VersionToken(c.Detection.Version)
	}
	return ink.CLI(c.ID).Render(c.ID) + "  " + ink.Faint().Render(state)
}

func (l *profileList) profileLine(ink rowInk, p *account.Status, c profileCols, now time.Time) string {
	star, here := " ", " "
	if p.Default {
		star = ink.Good().Render("★")
	}
	if p.Here {
		here = ink.Cursor().Render("⌂")
	}
	name := nameCell(p)
	nameInk := ink.Text()
	if name != p.Name {
		nameInk = ink.Warn()
	}
	out := star + here + " " + nameInk.Render(pad(clip(name, c.name), c.name))

	who, whoInk := l.who(p), ink.Dim()
	switch {
	case p.Login.SignedOut():
		whoInk = ink.Warn()
	case !p.Login.Known() && !p.IsPreset():
		whoInk = ink.Faint()
	}
	gap := strings.Repeat(" ", colGap)
	if c.who > 0 {
		out += gap + whoInk.Render(pad(clip(who, c.who), c.who))
	}
	if c.plan > 0 {
		out += gap + ink.Faint().Render(pad(onOneLine(p.Login.Plan), c.plan))
	}
	limitInk := ink.Dim()
	if w, ok := p.Usage.Tightest(now); p.Broken != "" || ok && w.Used(now) >= 90 {
		limitInk = ink.Warn()
	}
	return out + gap + limitInk.Render(limitCell(p, now, c.limit))
}

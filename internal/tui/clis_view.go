// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
)

func (s *clisScreen) View(f Frame) string {
	t := f.T
	if s.form != nil {
		return s.form.View(f.Width)
	}
	var foot []string
	switch {
	case s.ask != nil:
		foot = append([]string{""}, s.ask.view(t, f.Width)...)
	case s.err != "":
		foot = append([]string{""}, strings.Split(wrapped(t.Err, "  ", onOneLine(s.err), f.Width), "\n")...)
	}
	rows := max(3, f.Height-len(foot))
	body := ""
	switch {
	case len(s.list.rows) == 0 && s.loading:
		body = t.Faint.Render("  loading…")
	case len(s.list.rows) == 0:
	case f.Width >= minSplit:
		lw := listPane(f.Width)
		rw := f.Width - lw - 3
		body = twoPane(t, f.Width, rows, s.list.view(t, lw, rows, s.now()), strings.Join(cutLines(t, s.detail(t, rw, true), rows), "\n"))
	default:
		detail := s.detail(t, f.Width-4, false)
		listRows := min(len(s.list.rows), max(rows/2, rows-len(detail)-1))
		body = s.list.view(t, f.Width, listRows, s.now())
		if room := rows - listRows - 1; room > 2 {
			body += "\n\n    " + strings.Join(cutLines(t, detail, room), "\n    ")
		}
	}
	return body + strings.Join(append([]string{""}, foot...), "\n")
}

// cutLines keeps the first rows lines, the last one saying how many are gone.
func cutLines(t *Theme, lines []string, rows int) []string {
	if len(lines) <= rows {
		return lines
	}
	keep := max(0, rows-1)
	return append(slices.Clone(lines[:keep]), t.Faint.Render(fmt.Sprintf("… %d more lines", len(lines)-keep)))
}

// detailLabel is the label column of the detail pane.
const detailLabel = 10

// maxFolders is how many bound folders the detail pane lists.
const maxFolders = 4

// detail is what is known about the selected row, what needs fixing first. Not
// full leaves out what the row above it already says.
func (s *clisScreen) detail(t *Theme, width int, full bool) []string {
	c, p := s.list.selected()
	if c == nil {
		return nil
	}
	var out []string
	add := func(label string, values ...string) {
		for _, val := range values {
			if ansi.StringWidth(val) == 0 { // a style around nothing is not empty
				continue
			}
			for _, l := range strings.Split(flow(val, width-detailLabel), "\n") {
				out = append(out, t.Dim.Render(pad(label, detailLabel))+l)
				label = ""
			}
		}
	}
	version := func() {
		if !c.Detection.Installed {
			add(c.ID, "not installed")
			return
		}
		add(c.ID, adapter.VersionToken(c.Detection.Version), t.Faint.Render(tildePath(c.Detection.BinaryPath, s.home)))
	}
	if p == nil {
		out = append(out, t.Title.Render(c.ID), "")
		version()
		if a, ok := s.registry.ByID(c.ID); ok {
			if spec := a.Descriptor().Install; spec != nil {
				add("docs", spec.DocsURL)
			}
		}
		return out
	}

	title := t.Title.Render(p.Target())
	if p.Default {
		title += t.Good.Render("  ★ default")
	}
	if p.Here {
		title += t.Cursor.Render("  ⌂ this folder")
	}
	out = append(out, title)
	if p.Description != "" {
		out = append(out, strings.Split(wrapped(t.Dim, "", onOneLine(p.Description), width), "\n")...)
	}
	for _, w := range p.Warnings() {
		out = append(out, strings.Split(wrapped(t.Warn, "! ", onOneLine(w), width), "\n")...)
	}
	out = append(out, "")

	if full || p.Login.SignedOut() || p.Unknown != "" {
		who := s.list.who(p)
		if p.Login.SignedOut() {
			who = t.Warn.Render("signed out") + t.Faint.Render(" — L signs in")
		}
		add("account", who, t.Faint.Render(onOneLine(p.Unknown)))
	}
	if full {
		// A personal account's organization is only its own name again.
		if org := onOneLine(p.Login.Org); !strings.HasPrefix(org, p.Login.Account+"'s ") {
			add("org", org)
		}
		add("plan", onOneLine(p.Login.Plan))
		if !p.Login.Expires.IsZero() {
			add("until", p.Login.Expires.Local().Format("Jan 2 15:04"))
		}
	}
	label := "limits"
	for _, l := range usageLines(t, p.Usage, s.now(), width-detailLabel) {
		out = append(out, t.Dim.Render(pad(label, detailLabel))+l)
		label = ""
	}
	home := p.Home
	if p.IsStandard {
		home = c.Detection.ConfigHome
	}
	add("model", onOneLine(s.models[strings.TrimSuffix(p.Target(), "@standard")]))
	add("home", tildePath(home, s.home))
	add("env", strings.Join(p.EnvNames(), ", "))
	if p.TokenRef != "" {
		add("token", "stored")
	}
	for i, dir := range p.Bound {
		if i == maxFolders {
			add("", t.Faint.Render(fmt.Sprintf("and %d more", len(p.Bound)-i)))
			break
		}
		label := ""
		if i == 0 {
			label = "folders"
		}
		add(label, tildePath(dir, s.home))
	}
	if len(p.Failover) > 0 {
		add("failover", "→ "+strings.Join(p.Failover, " → "))
	}
	if full {
		out = append(out, "")
		version()
	}
	return out
}

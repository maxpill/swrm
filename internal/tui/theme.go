// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"github.com/charmbracelet/lipgloss"
)

// Theme is swrm's flat visual language: no borders, no boxes. Hierarchy
// comes from weight and colour, structure from alignment and a single rule
// above the status bar.
//
// Every colour is adaptive so the UI stays legible on light terminals —
// fixed 256-colour codes tuned on a dark background wash out badly on white.
// On a dark one the accents are the terminal's own ANSI colours, so swrm wears
// whatever theme the terminal does. The greys are not: themes put bright black
// anywhere from invisible to loud. They are tuned against a tinted background
// (Dracula's #282a36), where greys that read on pure black disappear:
// TestThemeGreysReadOnATintedBackground.
type Theme struct {
	Title     lipgloss.Style // headings
	TabActive lipgloss.Style // the selected tab in a segmented control
	Text      lipgloss.Style // default body text
	Dim       lipgloss.Style // secondary information
	Faint     lipgloss.Style // tertiary — separators, hints
	Cursor    lipgloss.Style // the ❯ gutter marker
	Selected  lipgloss.Style // the row under the cursor
	Highlight lipgloss.Style // the full-width bar behind a selected row
	Match     lipgloss.Style // characters matched by the fuzzy filter
	Warn      lipgloss.Style
	Err       lipgloss.Style
	Good      lipgloss.Style
	Rule      lipgloss.Style

	// CLI accents key on adapter/driver IDs.
	cli map[string]lipgloss.Style
}

func adaptive(light, dark string) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: light, Dark: dark}
}

var (
	colDim    = adaptive("241", "247")
	colFaint  = adaptive("245", "244")
	colRule   = adaptive("250", "239")
	colAccent = adaptive("25", "6")
	colWarn   = adaptive("130", "3")
	colErr    = adaptive("124", "1")
	colGood   = adaptive("28", "2")
	colBar    = adaptive("253", "239")
)

// cliColors are tuned per CLI so a badge is recognisable at a glance. The
// light variants are deliberately darker, not the same hue dimmed.
var cliColors = map[string]lipgloss.AdaptiveColor{
	"claude":      adaptive("166", "215"),
	"codex":       adaptive("26", "75"),
	"opencode":    adaptive("28", "78"),
	"antigravity": adaptive("91", "141"),
	"cursor":      adaptive("240", "245"),
}

func NewTheme() *Theme {
	base := lipgloss.NewStyle()
	// lipgloss asks the terminal for its background over stdin, once, the first
	// time an adaptive colour is drawn. Asked from Update it deadlocks against
	// bubbletea's input reader, so it is settled here.
	lipgloss.HasDarkBackground()
	t := &Theme{
		Title:     base.Bold(true),
		TabActive: base.Bold(true).Foreground(colAccent).Underline(true),
		Text:      base,
		Dim:       base.Foreground(colDim),
		Faint:     base.Foreground(colFaint),
		Cursor:    base.Foreground(colAccent).Bold(true),
		Selected:  base.Bold(true),
		Highlight: base.Bold(true).Background(colBar),
		Match:     base.Foreground(colAccent).Bold(true),
		Warn:      base.Foreground(colWarn),
		Err:       base.Foreground(colErr),
		Good:      base.Foreground(colGood),
		Rule:      base.Foreground(colRule),
		cli:       map[string]lipgloss.Style{},
	}
	for id, c := range cliColors {
		t.cli[id] = base.Foreground(c)
	}
	return t
}

// CLI returns the accent style for a CLI id, falling back to plain text for
// ones we don't know about.
func (t *Theme) CLI(id string) lipgloss.Style {
	if s, ok := t.cli[id]; ok {
		return s
	}
	return t.Text
}

// cliShort keeps every badge inside badgeWidth. "antigravity" is the only id
// that doesn't fit, and "agy" is what its own binary is called anyway.
var cliShort = map[string]string{"antigravity": "agy"}

// badgeWidth is the width of the CLI column — the longest short name
// ("opencode") plus nothing to spare, so the column never ragged-edges.
const badgeWidth = 8

// CLIBadge renders a fixed-width, accent-coloured CLI name.
func (t *Theme) CLIBadge(id string) string {
	return t.Ink(false).CLIBadge(id)
}

// rowInk is the palette one list row draws with.
//
// A selected row is wrapped in a full-width background bar, and a background
// cannot survive the reset that ends any nested style — the rest of the line
// loses it. So a selected row is composed as plain text and coloured exactly
// once, by the bar. Every row renderer asks the ink for its styles instead of
// reaching into the theme, and the flattening happens in one place.
type rowInk struct {
	t        *Theme
	selected bool
}

// Ink returns the styles a row should draw with.
func (t *Theme) Ink(selected bool) rowInk { return rowInk{t: t, selected: selected} }

// plain is the zero style: lipgloss emits no escape sequence for it, which is
// what keeps the bar continuous.
var plain = lipgloss.NewStyle()

func (i rowInk) style(s lipgloss.Style) lipgloss.Style {
	if i.selected {
		return plain
	}
	return s
}

func (i rowInk) Title() lipgloss.Style        { return i.style(i.t.Title) }
func (i rowInk) Text() lipgloss.Style         { return i.style(i.t.Text) }
func (i rowInk) Dim() lipgloss.Style          { return i.style(i.t.Dim) }
func (i rowInk) Faint() lipgloss.Style        { return i.style(i.t.Faint) }
func (i rowInk) Warn() lipgloss.Style         { return i.style(i.t.Warn) }
func (i rowInk) Err() lipgloss.Style          { return i.style(i.t.Err) }
func (i rowInk) Good() lipgloss.Style         { return i.style(i.t.Good) }
func (i rowInk) Match() lipgloss.Style        { return i.style(i.t.Match) }
func (i rowInk) Cursor() lipgloss.Style       { return i.style(i.t.Cursor) }
func (i rowInk) CLI(id string) lipgloss.Style { return i.style(i.t.CLI(id)) }

// CLIBadge renders a fixed-width CLI name in this row's ink.
func (i rowInk) CLIBadge(id string) string {
	name := id
	if short, ok := cliShort[id]; ok {
		name = short
	}
	return i.CLI(id).Render(pad(clip(name, badgeWidth), badgeWidth))
}

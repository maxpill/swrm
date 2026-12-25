// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Amber palette tuned adaptively for dark and light terminal backgrounds.
var (
	amberRow1 = adaptive("172", "220") // Top cap highlight: #FDE047 on dark, #D97706 on light
	amberRow2 = adaptive("172", "214") // Warm amber: #FBBF24 on dark, #D97706 on light
	amberRow3 = adaptive("130", "214") // Amber core: #F59E0B on dark, #B45309 on light
	amberRow4 = adaptive("130", "208") // Base glow: #D97706 on dark, #92400E on light
)

const (
	logoRow1 = "  ◢██████◣   ◢█◣     ◢█◣   ◢██████◣   ◢██◣   ◢██◣"
	logoRow2 = "  ███▄▄▄▄▄   ███     ███   ███▄▄▄██   ██▀█◣ ◢█▀██"
	logoRow3 = "  ▀▀▀▀▀███   ███  █  ███   ███▀▀██◣   ██  ███  ██"
	logoRow4 = "  ███████▀    ▀███▀███▀    ███  ▀██◣  ▀▀   ▀   ▀▀"
)

// Logo returns the smooth half-block swrm logo rendered in an amber gradient.
func Logo() string {
	b := lipgloss.NewStyle().Bold(true)
	return strings.Join([]string{
		b.Foreground(amberRow1).Render(logoRow1),
		b.Foreground(amberRow2).Render(logoRow2),
		b.Foreground(amberRow3).Render(logoRow3),
		b.Foreground(amberRow4).Render(logoRow4),
	}, "\n")
}

// Logo renders the swrm amber logo via the theme.
func (t *Theme) Logo() string {
	return Logo()
}

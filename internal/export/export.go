// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package export renders a session's conversation to markdown — the shape
// both `swrm export` and cross-CLI handoff write.
package export

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Markdown renders a session header plus one section per message. costUSD is
// included only when positive — a zero would claim "free" for sessions swrm
// simply cannot price. Optional fields (model, branch) appear only when the
// adapter recorded them; the message count always does, because a count of
// zero is a fact about the export, not a missing one.
func Markdown(s adapter.Session, msgs []adapter.Message, costUSD float64) string {
	var b strings.Builder
	title := adapter.StripControls(s.Title)
	if title == "" {
		title = "(untitled session)"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- cli: %s\n- session: %s\n", s.CLI, s.ID)
	if s.Model != "" {
		fmt.Fprintf(&b, "- model: %s\n", s.Model)
	}
	if s.Branch != "" {
		fmt.Fprintf(&b, "- branch: %s\n", s.Branch)
	}
	if s.Cwd != "" {
		fmt.Fprintf(&b, "- project: %s\n", adapter.StripControls(s.Cwd))
	}
	if !s.LastActiveAt.IsZero() {
		fmt.Fprintf(&b, "- last active: %s\n", s.LastActiveAt.Format(time.RFC3339))
	}
	if costUSD > 0 {
		fmt.Fprintf(&b, "- cost: $%.2f\n", costUSD)
	}
	fmt.Fprintf(&b, "- messages: %d\n", len(msgs))
	for _, m := range msgs {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", m.Speaker, strings.TrimRight(adapter.StripControls(m.Text), "\n"))
	}
	return b.String()
}

var slugRe = regexp.MustCompile(`[^a-z0-9-]+`)

// shortIDLen is how much of the session id disambiguates a filename.
const shortIDLen = 8

// Filename derives "<cli>-<title-slug>-<short-id>.md", falling back to the
// whole session id when the title yields nothing usable. Titles repeat across
// sessions ("fix the bug"), so the title alone would have one export silently
// replace another.
func Filename(s adapter.Session) string {
	slug := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s.Title), "-"), "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	id := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s.ID), "-"), "-")
	if slug == "" {
		return s.CLI + "-" + id + ".md"
	}
	if len(id) > shortIDLen {
		id = id[:shortIDLen]
	}
	if id == "" {
		return s.CLI + "-" + slug + ".md"
	}
	return s.CLI + "-" + slug + "-" + id + ".md"
}

// ShortID is the slug of the session id that disambiguates generated names.
func ShortID(s adapter.Session) string {
	id := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s.ID), "-"), "-")
	if len(id) > shortIDLen {
		id = id[:shortIDLen]
	}
	return id
}

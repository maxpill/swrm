// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"strings"
)

// Markers delimit a swrm-managed region inside a file swrm does not own.
// Everything outside the markers is the user's and is never touched.
type Markers struct {
	Start string
	End   string
}

var (
	// MarkdownMarkers for CLAUDE.md / AGENTS.md rules files.
	MarkdownMarkers = Markers{
		Start: "<!-- swrm:managed:start — edit via `swrm`, not here -->",
		End:   "<!-- swrm:managed:end -->",
	}
	// TOMLMarkers for comment-tolerant configs (Codex config.toml).
	TOMLMarkers = Markers{
		Start: "# swrm:managed:start — edit via `swrm`, not here",
		End:   "# swrm:managed:end",
	}
)

// UpsertBlock returns content with the managed region replaced by payload,
// appending a new region at the end when none exists. The bool reports
// whether content actually changed.
func UpsertBlock(content, payload string, m Markers) (string, bool, error) {
	block := m.Start + "\n" + strings.TrimRight(payload, "\n") + "\n" + m.End
	si, sc := findMarker(content, m.Start)
	ei, ec := findMarker(content, m.End)
	switch {
	case sc > 1 || ec > 1:
		return "", false, fmt.Errorf("corrupt managed markers (%d start, %d end)", sc, ec)
	case si == -1 && ei == -1:
		sep := "\n\n"
		if content == "" || strings.HasSuffix(content, "\n\n") {
			sep = ""
		} else if strings.HasSuffix(content, "\n") {
			sep = "\n"
		}
		return content + sep + block + "\n", true, nil
	case si == -1 || ei == -1 || ei < si:
		return "", false, fmt.Errorf("corrupt managed markers (start=%d end=%d)", si, ei)
	}
	updated := content[:si] + block + content[ei+len(m.End):]
	return updated, updated != content, nil
}

// ExtractBlock returns the current payload inside the managed region, or
// ok=false when no region exists.
func ExtractBlock(content string, m Markers) (payload string, ok bool) {
	si, _ := findMarker(content, m.Start)
	ei, _ := findMarker(content, m.End)
	if si == -1 || ei == -1 || ei < si {
		return "", false
	}
	inner := strings.TrimLeft(content[si+len(m.Start):ei], " \t\r")
	return strings.Trim(inner, "\n"), true
}

// BrokenBlock reports a managed region with only one marker, its end before
// its start, or a marker twice. stripBlock leaves such content untouched, so
// callers that read it back must refuse it rather than treat the stray marker
// as text.
func BrokenBlock(content string, m Markers) bool {
	si, sc := findMarker(content, m.Start)
	ei, ec := findMarker(content, m.End)
	return (si == -1) != (ei == -1) || (si != -1 && ei < si) || sc > 1 || ec > 1
}

// findMarker matches marker only when it has a line to itself (trailing blanks
// aside), so an inline comment or string literal holding the text is never
// taken for a boundary. A markdown marker closes itself, so text an append
// glued to it does not hide it.
func findMarker(content, marker string) (first, count int) {
	first = -1
	for off := 0; off < len(content); {
		i := strings.Index(content[off:], marker)
		if i < 0 {
			break
		}
		pos := off + i
		end := pos + len(marker)
		atStart := pos == 0 || content[pos-1] == '\n'
		rest := strings.TrimLeft(content[end:], " \t")
		atEnd := strings.HasSuffix(marker, "-->") || rest == "" || rest[0] == '\n' || rest[0] == '\r'
		if atStart && atEnd {
			if first < 0 {
				first = pos
			}
			count++
		}
		off = end
	}
	return first, count
}

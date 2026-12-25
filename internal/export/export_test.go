// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package export

import (
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestMarkdown(t *testing.T) {
	s := adapter.Session{
		CLI: "claude", ID: "abc", Title: "Fix the pricing table",
		Cwd: "/w/swrm", Model: "opus-5", Branch: "main",
		LastActiveAt: time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC),
	}
	msgs := []adapter.Message{
		{Speaker: "You", Text: "fix the pricing table"},
		{Speaker: "Assistant", Text: "Done.\n\n```go\nprice := 3\n```"},
	}
	doc := Markdown(s, msgs, 12.34)
	for _, want := range []string{
		"# Fix the pricing table",
		"- cli: claude",
		"- model: opus-5",
		"- branch: main",
		"- project: /w/swrm",
		"- cost: $12.34",
		"- messages: 2",
		"## You",
		"## Assistant",
		"```go\nprice := 3\n```",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %q:\n%s", want, doc)
		}
	}
}

// Branches and models a session never recorded are blank, not literally
// empty dashes — the lines just drop. Cost stays quiet when swrm has no
// number to back it. Message count is always emitted, including zero.
func TestMarkdownOmitsMissingMetadata(t *testing.T) {
	doc := Markdown(adapter.Session{CLI: "codex", ID: "x"}, nil, 0)
	for _, banned := range []string{"model:", "branch:", "cost"} {
		if strings.Contains(doc, banned) {
			t.Errorf("expected %q to be omitted:\n%s", banned, doc)
		}
	}
	if !strings.Contains(doc, "- messages: 0") {
		t.Errorf("expected an explicit messages: 0 line:\n%s", doc)
	}
}

// A session swrm cannot price must not be exported as free.
func TestMarkdownOmitsZeroCost(t *testing.T) {
	doc := Markdown(adapter.Session{CLI: "codex", ID: "x"}, nil, 0)
	if strings.Contains(doc, "cost") {
		t.Errorf("zero cost rendered:\n%s", doc)
	}
	if !strings.Contains(doc, "(untitled session)") {
		t.Errorf("no title fallback:\n%s", doc)
	}
}

func TestFilename(t *testing.T) {
	for _, tc := range []struct{ title, id, want string }{
		{"Fix the pricing table!", "abc", "claude-fix-the-pricing-table-abc.md"},
		{"Fix the pricing table!", "0f3a9c21-7b1e-4d55-9a0e-1c2d3e4f5a6b", "claude-fix-the-pricing-table-0f3a9c21.md"},
		{"", "abc-123", "claude-abc-123.md"},
		{"???", "xyz", "claude-xyz.md"},
		{strings.Repeat("very long title ", 10), "abc", "claude-very-long-title-very-long-title-very-long-title-abc.md"},
	} {
		got := Filename(adapter.Session{CLI: "claude", ID: tc.id, Title: tc.title})
		if got != tc.want {
			t.Errorf("Filename(%q) = %q, want %q", tc.title, got, tc.want)
		}
		if strings.Contains(got, "/") {
			t.Errorf("filename %q could escape the directory", got)
		}
	}
}

func TestMarkdownStripsControlsButKeepsLayout(t *testing.T) {
	s := adapter.Session{CLI: "claude", ID: "x", Title: "t\x1b[31mitle", Cwd: "/w/\x1b]52;c;AAAA\x07p"}
	got := Markdown(s, []adapter.Message{{Speaker: "You", Text: "a\x1b[1mb\x1b[0m\n\tc\x00"}}, 0)
	if strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0) || strings.ContainsRune(got, 7) {
		t.Errorf("control bytes survived: %q", got)
	}
	for _, want := range []string{"# title\n", "- project: /w/p\n", "\nab\n\tc\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

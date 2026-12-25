// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"context"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcerptWindowsAroundTheHit(t *testing.T) {
	text := strings.Repeat("filler words here. ", 40) +
		"the unicode parser drops runes. " +
		strings.Repeat("more filler after. ", 40)

	m := Excerpt(text, []string{"unicode"}, 80)
	if m.Empty() {
		t.Fatal("no excerpt for a term that is present")
	}
	if !strings.Contains(m.Text, "unicode") {
		t.Errorf("excerpt does not contain the term: %q", m.Text)
	}
	if len([]rune(m.Text)) > 100 {
		t.Errorf("excerpt is %d runes, well over the 80 asked for: %q", len([]rune(m.Text)), m.Text)
	}
}

// The spans are what a caller styles, so they must land on the term itself.
func TestExcerptSpansPointAtTheTerm(t *testing.T) {
	m := Excerpt("the unicode parser", []string{"unicode"}, 80)
	if len(m.Spans) == 0 {
		t.Fatal("no spans marked")
	}
	runes := []rune(m.Text)
	s := m.Spans[0]
	if s[0] < 0 || s[1] > len(runes) || s[0] >= s[1] {
		t.Fatalf("span %v is out of range for %d runes", s, len(runes))
	}
	if got := strings.ToLower(string(runes[s[0]:s[1]])); got != "unicode" {
		t.Errorf("span covers %q, want %q", got, "unicode")
	}
}

func TestExcerptIsCaseInsensitive(t *testing.T) {
	if Excerpt("The UNICODE Parser", []string{"unicode"}, 80).Empty() {
		t.Error("a differently-cased term did not match")
	}
}

func TestExcerptEmptyWhenNothingMatches(t *testing.T) {
	if !Excerpt("nothing relevant here", []string{"zzzz"}, 80).Empty() {
		t.Error("got an excerpt for a term that is absent")
	}
	if !Excerpt("some text", nil, 80).Empty() {
		t.Error("got an excerpt with no terms at all")
	}
}

// A row is one line, so an excerpt spanning a newline must not break it — and
// flattening must not invalidate the spans it carries.
func TestFlattenCollapsesNewlinesAndKeepsSpansValid(t *testing.T) {
	m := Excerpt("first line\nthe unicode parser\nthird line", []string{"unicode"}, 200)
	if m.Empty() {
		t.Fatal("no excerpt")
	}
	f := m.Flatten()
	if strings.ContainsAny(f.Text, "\n\r\t") {
		t.Errorf("flattened text still has whitespace breaks: %q", f.Text)
	}
	runes := []rune(f.Text)
	for _, s := range f.Spans {
		if s[0] < 0 || s[1] > len(runes) {
			t.Errorf("span %v out of range after flattening (%d runes)", s, len(runes))
		}
	}
}

func TestExcerptsReturnsSeveralNonOverlappingWindows(t *testing.T) {
	text := "unicode here. " + strings.Repeat("pad ", 60) + "unicode again there."
	ms := Excerpts(text, []string{"unicode"}, 40, 2)
	if len(ms) != 2 {
		t.Fatalf("got %d excerpts, want 2", len(ms))
	}
	if ms[0].Text == ms[1].Text {
		t.Error("the two excerpts are identical — the scan did not advance")
	}
}

// A hit at the very start or very end must not slice outside the text.
func TestExcerptHandlesHitsAtTheEdges(t *testing.T) {
	if m := Excerpt("unicode at the start of things", []string{"unicode"}, 20); m.Empty() {
		t.Error("no excerpt for a hit at the start")
	}
	if m := Excerpt("things ending in unicode", []string{"unicode"}, 20); m.Empty() {
		t.Error("no excerpt for a hit at the end")
	}
}

// Multi-byte text must be windowed by runes, not bytes: slicing a rune in two corrupts it.
func TestExcerptDoesNotSplitRunes(t *testing.T) {
	text := strings.Repeat("zażółć gęślą jaźń ", 20) + "unicode " + strings.Repeat("zażółć ", 20)
	m := Excerpt(text, []string{"unicode"}, 60)
	if m.Empty() {
		t.Fatal("no excerpt")
	}
	if strings.ContainsRune(m.Text, '�') {
		t.Errorf("excerpt contains a replacement rune, so a character was split: %q", m.Text)
	}
}

func TestFlattenKeepsSpansAlignedAfterTrim(t *testing.T) {
	m := Match{Text: "\n\n  héllo world", Spans: [][2]int{{4, 9}}}
	f := m.Flatten()
	r := []rune(f.Text)
	if f.Text != "héllo world" || string(r[f.Spans[0][0]:f.Spans[0][1]]) != "héllo" {
		t.Errorf("Flatten = %+v", f)
	}
}

func TestExcerptNextToAHugeBlobStaysBounded(t *testing.T) {
	blob := strings.Repeat("A", 1<<20)
	m := Excerpt(blob+" needle "+blob, []string{"needle"}, 120)
	if n := utf8.RuneCountInString(m.Text); n > 120+2*16 {
		t.Fatalf("excerpt is %d runes", n)
	}
	if !strings.Contains(m.Text, "needle") {
		t.Errorf("excerpt lost the hit: %q", m.Text)
	}
}

func TestExcerptNeverTrimsPastTheHit(t *testing.T) {
	// No whitespace at all: CJK text or a long URL.
	text := strings.Repeat("字", 30) + "needle" + strings.Repeat("字", 200)
	m := Excerpt(text, []string{"needle"}, 40)
	if !strings.Contains(m.Text, "needle") {
		t.Errorf("excerpt moved past the hit: %q", m.Text)
	}
}

func TestSnippetTermsMatchTheIndexTokens(t *testing.T) {
	q, _ := ParseQuery("go API")
	got := SnippetTerms(q)
	if len(got) != 1 || got[0] != "api" {
		t.Errorf("SnippetTerms = %q, want [api]", got)
	}
}

func TestSnippetsStripTerminalEscapes(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"a": "before \x1b]52;c;ZXZpbA==\x07 unicode \x1b[2J parser after",
	})
	q, _ := ParseQuery("unicode")
	got := Snippets(context.Background(), snippetResults(sessions), q, 0)
	if strings.ContainsRune(got[0].Snippet, 0x1b) || strings.ContainsRune(got[0].Snippet, 0x07) {
		t.Fatalf("snippet carries a terminal escape: %q", got[0].Snippet)
	}
	if m := got[0].Match; len(m.Spans) == 0 || string([]rune(m.Text)[m.Spans[0][0]:m.Spans[0][1]]) != "unicode" {
		t.Errorf("match offsets drifted from the stripped text: %+v", m)
	}
}

// A fragment inside the identifier would highlight every "tool" first.
func TestSnippetTermsPreferTheWholeIdentifier(t *testing.T) {
	q, _ := ParseQuery("TOOL_M4_OK")
	if got := SnippetTerms(q); !slices.Equal(got, []string{"tool_m4_ok"}) {
		t.Errorf("SnippetTerms = %q, want [tool_m4_ok]", got)
	}
}

func TestSnippetsSurviveTranscriptPanic(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": panicBody})
	results := []Result{{Doc: Doc{CLI: sessions[0].CLI, SessionID: "a", SourcePath: sessions[0].SourcePath}}}
	q, _ := ParseQuery("pricing")
	if got := Snippets(context.Background(), results, q, 1); got[0].Snippet != "" {
		t.Errorf("snippet = %q, want none from a read that panicked", got[0].Snippet)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maxpill/swrm/internal/adapter"
)

// Match is an excerpt plus the rune offsets of the terms found inside it.
//
// Offsets rather than pre-styled text: search has no business importing a
// styling library, and the caller knows whether it is painting a terminal, a
// pipe or a test.
type Match struct {
	Text  string
	Spans [][2]int // [start, end) rune offsets into Text
}

// Empty reports that nothing matched.
func (m Match) Empty() bool { return m.Text == "" }

const (
	// snippetWidth is about what fits in a session row's tail once the title
	// has had its share.
	snippetWidth = 120
	// maxSnippetScan bounds the search for a hit. A transcript can be
	// megabytes and the first occurrence is nearly always early.
	maxSnippetScan = 2 << 20
)

// Excerpt returns a window of at most width runes around the first term hit,
// trimmed to word boundaries, with every term occurrence inside the window
// marked. The zero Match means nothing matched.
func Excerpt(text string, terms []string, width int) Match {
	ms := Excerpts(text, terms, width, 1)
	if len(ms) == 0 {
		return Match{}
	}
	return ms[0]
}

// Excerpts returns up to n non-overlapping windows, earliest first.
func Excerpts(text string, terms []string, width, n int) []Match {
	if width <= 0 {
		width = snippetWidth
	}
	if len(text) > maxSnippetScan {
		text = text[:maxSnippetScan]
	}
	needles := make([]string, 0, len(terms))
	for _, t := range terms {
		if t = Fold(strings.TrimSpace(t)); t != "" {
			needles = append(needles, t)
		}
	}
	if len(needles) == 0 {
		return nil
	}

	runes := []rune(text)
	lower := []rune(Fold(text))

	var out []Match
	from := 0
	for len(out) < n {
		at, needle := firstHit(lower, needles, from)
		if at < 0 {
			break
		}
		// Centre the window on the hit, then pull it back inside the text.
		start := max(0, at-width/3)
		end := min(len(runes), start+width)
		start = max(0, min(start, max(0, end-width)))
		start, end = trimToWords(runes, start, end, at)

		window := string(runes[start:end])
		out = append(out, Match{
			Text:  window,
			Spans: spansIn(lower[start:end], needles),
		})
		from = at + len([]rune(needle))
	}
	return out
}

// firstHit returns the earliest position at or after from where any needle
// occurs, and which needle it was.
func firstHit(lower []rune, needles []string, from int) (int, string) {
	best, bestNeedle := -1, ""
	for _, needle := range needles {
		if i := indexRunes(lower, []rune(needle), from); i >= 0 && (best < 0 || i < best) {
			best, bestNeedle = i, needle
		}
	}
	return best, bestNeedle
}

func indexRunes(hay, needle []rune, from int) int {
	if len(needle) == 0 || from >= len(hay) {
		return -1
	}
	for i := from; i+len(needle) <= len(hay); i++ {
		hit := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				hit = false
				break
			}
		}
		if hit {
			return i
		}
	}
	return -1
}

// spansIn marks every needle occurrence in a window.
func spansIn(lower []rune, needles []string) [][2]int {
	var spans [][2]int
	for _, needle := range needles {
		nr := []rune(needle)
		for i := 0; ; {
			at := indexRunes(lower, nr, i)
			if at < 0 {
				break
			}
			spans = append(spans, [2]int{at, at + len(nr)})
			i = at + len(nr)
		}
	}
	return spans
}

// maxWordTrim caps how far an edge moves looking for whitespace, so a hit
// beside a base64 blob or inside CJK text keeps a bounded excerpt.
const maxWordTrim = 16

// trimToWords pulls the window edges to whitespace so an excerpt does not start
// or end mid-word, never moving start past the hit at hit.
func trimToWords(runes []rune, start, end, hit int) (int, int) {
	for i := 0; i < maxWordTrim && start > 0 && start < hit && !isSpace(runes[start-1]); i++ {
		start++
	}
	for i := 0; i < maxWordTrim && end < len(runes) && end > 0 && !isSpace(runes[end-1]); i++ {
		end++
	}
	return start, min(end, len(runes))
}

func isSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// Flatten collapses whitespace so an excerpt fits on one line.
func (m Match) Flatten() Match {
	if m.Text == "" {
		return m
	}
	// Rewriting the text would invalidate the spans, so replace each
	// whitespace rune in place and keep the length identical.
	runes := []rune(m.Text)
	for i, r := range runes {
		if r == '\n' || r == '\r' || r == '\t' {
			runes[i] = ' '
		}
	}
	full := string(runes)
	text := strings.TrimSpace(full)
	lead := utf8.RuneCountInString(full[:len(full)-len(strings.TrimLeftFunc(full, unicode.IsSpace))])
	n := utf8.RuneCountInString(text)
	spans := make([][2]int, 0, len(m.Spans))
	for _, sp := range m.Spans {
		a, b := max(sp[0]-lead, 0), min(sp[1]-lead, n)
		if a < b {
			spans = append(spans, [2]int{a, b})
		}
	}
	return Match{Text: text, Spans: spans}
}

// Snippets fills Result.Snippet for the first limit results by reading their
// transcripts.
//
// This cannot be folded into Search. A snippet depends on the query, so it
// can't be precomputed at index time; and producing one needs transcript I/O,
// which Search must never do because the TUI calls Search from Update.
func Snippets(ctx context.Context, results []Result, q Query, limit int) []Result {
	if limit <= 0 || limit > len(results) {
		limit = len(results)
	}
	terms := SnippetTerms(q)
	if len(terms) == 0 {
		return results
	}
	out := make([]Result, len(results))
	copy(out, results)
	sem := make(chan struct{}, scanWorkers())
	var wg sync.WaitGroup
	for i := range limit {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(r *Result) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() { _ = recover() }() // a parser bug leaves the excerpt empty
			r.fillSnippet(ctx, terms)
		}(&out[i])
	}
	wg.Wait()
	return out
}

// fillSnippet reads r's transcript and sets its excerpt; a transcript that
// cannot be read leaves it empty.
func (r *Result) fillSnippet(ctx context.Context, terms []string) {
	a, ok := adapter.ByID(r.Doc.CLI)
	if !ok || !a.Capabilities().IndexableTranscript {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	text, err := a.Transcript(rctx, r.Doc.session())
	if err != nil {
		return
	}
	text = adapter.StripControls(text)
	if m := Excerpt(text, terms, snippetWidth); !m.Empty() {
		r.Snippet = m.Flatten().Text
		r.Match = m.Flatten()
	}
}

// SnippetTerms are the query tokens the index matched on, so a term it
// ignored ("go") is not highlighted inside other words ("ago"); a fragment of
// an identifier the query also holds ("tool" in tool_m4_ok) is left out.
func SnippetTerms(q Query) []string {
	toks := Tokenize(q.TermText())
	terms := make([]string, 0, len(toks))
	for tok := range toks {
		inside := false
		for o := range toks {
			inside = inside || (o != tok && strings.Contains(o, tok))
		}
		if !inside {
			terms = append(terms, tok)
		}
	}
	sort.Strings(terms)
	return terms
}

// session rebuilds just enough of a Session for an adapter to read the
// transcript back.
func (d Doc) session() adapter.Session {
	return adapter.Session{
		CLI: d.CLI, ID: d.SessionID, Cwd: d.Cwd,
		SourcePath: d.SourcePath, Fingerprint: d.Fingerprint,
	}
}

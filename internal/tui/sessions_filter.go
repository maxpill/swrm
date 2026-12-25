// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

type indexBuiltMsg struct {
	index *search.Index
	err   error
}

// buildIndexCmd builds the content-search index off the paint path. The
// first content search on a machine pays for it; every later one is a map
// lookup.
func buildIndexCmd(sessions []adapter.Session) tea.Cmd {
	sessions = append([]adapter.Session(nil), sessions...)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		idx, _, err := search.Update(ctx, sessions)
		return indexBuiltMsg{index: idx, err: err}
	}
}

// startFilter opens the search box. The index behind it loads meanwhile, so
// what was said in a conversation is found by the time a word is typed.
func (s *sessionsScreen) startFilter() tea.Cmd {
	s.filtering = true
	s.filter.Focus()
	if s.index != nil || s.indexing {
		return textinput.Blink
	}
	s.indexing = true
	return tea.Batch(textinput.Blink, s.spin.Tick, buildIndexCmd(s.cache.Sessions))
}

func (s *sessionsScreen) updateFilter(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up":
		s.moveCursor(-1)
		return s.previewSelected()
	case "down":
		s.moveCursor(1)
		return s.previewSelected()
	case "enter":
		s.filtering = false
		s.filter.Blur()
		return s.previewSelected()
	case "esc":
		s.filtering = false
		s.filter.Blur()
		return s.clearFilter()
	}
	var cmd tea.Cmd
	before := s.filter.Value()
	s.filter, cmd = s.filter.Update(msg)
	if s.filter.Value() == before {
		return cmd
	}
	return tea.Batch(cmd, s.applyFilter())
}

// contentHit is a content-search result for one session: its rank and the
// excerpt showing why it matched, once that read has landed.
type contentHit struct {
	score   int
	snippet search.Match
}

func (s *sessionsScreen) clearFilter() tea.Cmd {
	s.filter.SetValue("")
	s.seatedQuery = "" // clearing keeps following the selected session
	s.contentHits, s.snippetsFor, s.queryErr = nil, "", nil
	s.supersedeSnippets()
	s.previewOf = ""
	s.rebuild()
	return s.previewSelected()
}

// applyFilter runs the search box: names at once, and what was said in the
// conversations as soon as the index is there.
func (s *sessionsScreen) applyFilter() tea.Cmd {
	s.supersedeSnippets()
	raw := s.filter.Value()
	q, err := search.ParseQuery(raw)
	s.contentHits, s.snippetsFor = nil, ""
	if err != nil || len(q.Terms) == 0 || s.index == nil {
		s.rebuild()
		return s.previewSelected()
	}
	// Search itself is pure memory, so it is legal here. Excerpts are not:
	// they read transcripts, so they come back through a command.
	results := s.index.SearchQuery(q, 0)
	s.contentHits = make(map[string]contentHit, len(results))
	for _, r := range results {
		s.contentHits[r.Doc.Key()] = contentHit{score: r.Score}
	}
	s.rebuild()
	cmds := []tea.Cmd{s.previewSelected()}
	if results = s.needExcerpts(results); len(results) > 0 {
		seq := s.snippetSeq
		cmds = append(cmds, tea.Tick(snippetDebounce, func(time.Time) tea.Msg {
			return snippetTickMsg{seq: seq, results: results, q: q, raw: raw}
		}))
	}
	return tea.Batch(cmds...)
}

// needExcerpts orders the hits by where the list shows them: those it lists for
// what was said come first, as their excerpt is on the page.
func (s *sessionsScreen) needExcerpts(results []search.Result) []search.Result {
	at := make(map[string]int, len(s.rows))
	for i, r := range s.rows {
		if r.inside {
			at[session.Key(r.session)] = i - len(s.rows)
		}
	}
	results = slices.Clone(results)
	slices.SortStableFunc(results, func(a, b search.Result) int { return at[a.Doc.Key()] - at[b.Doc.Key()] })
	return results
}

// snippetDebounce is how long the filter box must sit still before excerpts
// are read: every keystroke would otherwise start a read of up to 30
// transcripts.
const snippetDebounce = 150 * time.Millisecond

// excerptsShown is how many hits get an excerpt: what can plausibly be on screen.
const excerptsShown = 30

// snippetTickMsg fires snippetDebounce after a query; seq says which one.
type snippetTickMsg struct {
	seq     int
	results []search.Result
	q       search.Query
	raw     string
}

// supersedeSnippets drops the pending tick and stops the read in flight for an
// earlier query.
func (s *sessionsScreen) supersedeSnippets() {
	s.snippetSeq++
	if s.snippetCancel != nil {
		s.snippetCancel()
		s.snippetCancel = nil
	}
}

// snippetsMsg carries excerpts for the query they were computed for.
type snippetsMsg struct {
	seq      int
	forQuery string
	byKey    map[string]search.Match
}

// snippetsCmd reads the matched transcripts to produce excerpts. It carries the
// query it ran for, because a slow read must not overwrite the excerpts of a
// query the user has already typed past.
func snippetsCmd(ctx context.Context, cancel context.CancelFunc, seq int, results []search.Result, q search.Query, raw string) tea.Cmd {
	return func() tea.Msg {
		defer cancel()
		withText := search.Snippets(ctx, results, q, excerptsShown)
		byKey := make(map[string]search.Match, excerptsShown)
		for _, r := range withText {
			if !r.Match.Empty() {
				byKey[r.Doc.Key()] = r.Match
			}
		}
		return snippetsMsg{seq: seq, forQuery: raw, byKey: byKey}
	}
}

// matchName reports whether what a session is called holds every word: its
// title, project, CLI or tags. The indices mark the words in the title.
func (s *sessionsScreen) matchName(sess adapter.Session, meta *session.SessionMeta, words []string) (score int, idx []int, ok bool) {
	title := []rune(search.Fold(sess.Title))
	rest := []string{search.Fold(s.projectOf(sess.Cwd)), sess.CLI}
	if meta != nil {
		for _, tag := range meta.Tags {
			rest = append(rest, search.Fold(tag))
		}
	}
	for _, w := range words {
		word := []rune(search.Fold(w))
		at := indexRunes(title, word)
		switch {
		case at >= 0:
			if score += 4; at == 0 || isBoundary(title[at-1]) {
				score += 2
			}
			for i := range word {
				idx = append(idx, at+i)
			}
		case slices.ContainsFunc(rest, func(f string) bool { return strings.Contains(f, string(word)) }):
			score++
		default:
			return 0, nil, false
		}
	}
	slices.Sort(idx)
	return score, slices.Compact(idx), true
}

// matchLetters is the last resort, for a word typed with letters missing: they
// only have to appear in order.
func matchLetters(sess adapter.Session, query string) (score int, idx []int, ok bool) {
	score, idx, ok = fuzzyMatch(query, sess.Title)
	if inPath, _, found := fuzzyMatch(query, sess.Cwd); found && (!ok || inPath > score) {
		score, ok = inPath, true
	}
	return score, idx, ok
}

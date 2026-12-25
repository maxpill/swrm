// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

// scored pairs a session with how it matched the search box.
type scored struct {
	sess   adapter.Session
	score  int
	match  []int
	pin    bool
	inside bool // found by what was said, not by its name
}

// rebuild recomputes the visible rows from the cache, the search box and the
// order. Pure in-memory work — safe to call from Update.
func (s *sessionsScreen) rebuild() {
	// The search box speaks the same grammar as `swrm search`, parsed once per
	// rebuild rather than once per row. Field filters hard-exclude.
	// The cursor follows the session, not the row number: a scan landing or a
	// pin re-sorts the list, and enter/trash/export must still act on the row
	// the user was looking at.
	prev, hadPrev := s.selected()
	s.query, s.queryErr = search.ParseQuery(s.filter.Value())
	query := s.query.TermText()
	hits := make([]scored, 0, len(s.cache.Sessions))
	var loose []scored
	for _, sess := range s.cache.Sessions {
		meta := s.cache.Meta[session.Key(sess)]
		if meta != nil && meta.Trashed || !s.query.MatchesSession(sess) || !s.inScope(sess) {
			continue
		}
		h := scored{sess: sess, pin: meta != nil && meta.Pinned}
		var ok bool
		if h.score, h.match, ok = s.matchName(sess, meta, s.query.Terms); ok {
			hits = append(hits, h)
		} else if hit, said := s.contentHits[session.Key(sess)]; said {
			h.score, h.inside = hit.score, true
			hits = append(hits, h)
		} else if h.score, h.match, ok = matchLetters(sess, query); ok {
			loose = append(loose, h)
		}
	}
	if len(hits) == 0 && !s.indexing {
		hits = loose
	}

	// A search ranks names first, then by match quality; browsing uses the
	// chosen order. Pins lead either way.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].inside != hits[j].inside {
			return hits[j].inside
		}
		if hits[i].pin != hits[j].pin {
			return hits[i].pin
		}
		if query != "" && hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if s.sortByCost {
			ci, cj := s.costs[session.Key(hits[i].sess)], s.costs[session.Key(hits[j].sess)]
			if ci != cj {
				return ci > cj
			}
		}
		if cmp := hits[i].sess.LastActiveAt.Compare(hits[j].sess.LastActiveAt); cmp != 0 {
			return cmp > 0
		}
		if cmp := strings.Compare(hits[i].sess.CLI, hits[j].sess.CLI); cmp != 0 {
			return cmp < 0
		}
		return hits[i].sess.ID < hits[j].sess.ID
	})

	s.rows = s.rows[:0]
	// "new chat" leads the list: starting one is the other thing you come
	// here to do.
	s.rows = append(s.rows, visibleRow{isNewChat: true})
	// Days group a timeline. Ranked rows are in another order, where a day
	// heading would turn up over nearly every one.
	switch {
	case query != "":
		s.buildResults(hits)
	case s.sortByCost:
		for _, h := range hits {
			s.rows = append(s.rows, visibleRow{session: h.sess})
		}
	default:
		s.buildDays(hits)
	}
	s.cursor = clampIndex(s.cursor, len(s.rows))
	if hadPrev {
		for i, r := range s.rows {
			if !r.isHeader && !r.isNewChat && r.session.CLI == prev.CLI && r.session.ID == prev.ID {
				s.cursor = i
				break
			}
		}
	}
	// A new query seats the cursor on its top hit. One without any leaves it on
	// the new-chat row, where enter starts a chat, so the next hits seat it again.
	first := slices.IndexFunc(s.rows, func(r visibleRow) bool { return !r.isHeader && !r.isNewChat })
	if first < 0 {
		s.seatedQuery = ""
	} else if q := s.filter.Value(); q != s.seatedQuery {
		s.cursor, s.seatedQuery = first, q
	}
	s.skipHeading(1)
	if s.cursor < len(s.rows) && s.rows[s.cursor].isHeader {
		s.skipHeading(-1)
	}
}

// buildResults lists what a search found: sessions by name, then under a
// heading those that only say it, each over the line that does.
func (s *sessionsScreen) buildResults(hits []scored) {
	reading := s.snippetsFor != s.filter.Value()
	heading, n := -1, 0
	for _, h := range hits {
		if h.inside && heading < 0 {
			heading = len(s.rows)
			s.rows = append(s.rows, visibleRow{isHeader: true, heading: "In conversations"})
		}
		s.rows = append(s.rows, visibleRow{session: h.sess, match: h.match, inside: h.inside})
		if !h.inside {
			continue
		}
		s.rows[heading].count++
		// The excerpt's line is there before it is read, so the list does not
		// move under the cursor when it lands.
		excerpt := s.contentHits[session.Key(h.sess)].snippet
		if n++; !excerpt.Empty() || reading && n <= excerptsShown {
			s.rows = append(s.rows, visibleRow{isHeader: true, excerpt: &excerpt})
		}
	}
}

// inScope reports whether a session belongs to the project the list is
// narrowed to: its directory or one below it. The home directory is where
// sessions without a project start, so there it is that directory alone.
// Case folds only where the file system does (config.PathKey).
func (s *sessionsScreen) inScope(sess adapter.Session) bool {
	if s.scope == "" {
		return true
	}
	cwd, scope := config.PathKey(filepath.Clean(sess.Cwd)), config.PathKey(s.scope)
	if cwd == scope {
		return true
	}
	return scope != config.PathKey(s.home) && strings.HasPrefix(cwd, scope+string(filepath.Separator))
}

// toggleScope narrows the list to the selected session's project, or to the one
// swrm was started in, and back.
func (s *sessionsScreen) toggleScope() tea.Cmd {
	dir := s.workDir
	if cur, ok := s.selected(); ok {
		dir = cur.Cwd
	}
	switch {
	case s.scope != "":
		s.scope = ""
	case dir == "":
		s.note = "this session has no project recorded"
		return nil
	default:
		s.scope = filepath.Clean(dir)
	}
	return s.applyFilter()
}

// buildDays lists what is running now, then pinned sessions, then the rest under a heading per day that
// totals what is under it.
func (s *sessionsScreen) buildDays(hits []scored) {
	last, head := "", 0
	now := s.now()
	active, hits := s.takeActive(hits)
	if len(active) > 0 {
		s.rows = append(s.rows, visibleRow{isHeader: true, heading: "Active", count: len(active)})
		for _, h := range active {
			s.rows = append(s.rows, visibleRow{session: h.sess, match: h.match, active: true})
		}
	}
	today := dayHeading(now, now)
	for _, h := range hits {
		title := "Pinned"
		if !h.pin {
			title = dayHeading(h.sess.LastActiveAt, now)
		}
		if title != last {
			last, head = title, len(s.rows)
			s.rows = append(s.rows, visibleRow{isHeader: true, heading: title})
		}
		s.rows[head].count++
		s.rows[head].cost += s.costs[session.Key(h.sess)]
		s.rows = append(s.rows, visibleRow{session: h.sess, match: h.match, clock: !h.pin && title != today})
	}
}

func dayHeading(at, now time.Time) string {
	day := at.In(time.Local)
	today := now.In(time.Local)
	dayDate := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	todayDate := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	// Calendar arithmetic, not 24h: across a DST change yesterday's midnight
	// is 23 or 25 hours back.
	switch {
	case dayDate.Equal(todayDate):
		return "Today"
	case dayDate.Equal(todayDate.AddDate(0, 0, -1)):
		return "Yesterday"
	case day.Year() != today.Year():
		return day.Format("Mon Jan 2 2006")
	default:
		return day.Format("Mon Jan 2")
	}
}

// projectOf is what the list calls the place a session ran in.
func (s *sessionsScreen) projectOf(cwd string) string {
	if id := race.IDIn(s.raceDir, cwd); id != "" {
		return "race " + id
	}
	return projectName(cwd, s.home)
}

// projectName is the directory a session ran in, ~ for the home directory:
// that one is where sessions without a project start.
func projectName(cwd, home string) string {
	if cwd == "" || cwd == "." || cwd == "/" {
		return ""
	}
	if cwd == home {
		return "~"
	}
	return filepath.Base(cwd)
}

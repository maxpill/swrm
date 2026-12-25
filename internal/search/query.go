// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Query is a parsed search expression: free text plus field filters.
//
// One grammar serves both the TUI's filter box and `swrm search`, because two
// implementations of "what does cli: mean" drift apart the moment either gains
// a key.
//
// Filters AND across keys and OR within one, so `cli:claude cli:codex
// branch:main` means "claude or codex, on main".
type Query struct {
	Terms   []string // free text, tokenized for the index and fuzzy-matched
	CLI     []string
	Project []string // matched against the last element of Cwd
	Path    []string // substring of Cwd
	Branch  []string
	Model   []string
	After   time.Time // sessions last active at or after
	Before  time.Time // sessions last active at or before
	Raw     string
}

// queryKeys is closed on purpose. An unrecognised prefix stays free text,
// which is what stops "https://example.com" and "TODO:fix" from being read as
// filters for keys nobody defined.
var queryKeys = map[string]bool{
	"cli": true, "project": true, "path": true,
	"branch": true, "model": true, "after": true, "before": true,
}

// ParseQuery parses an expression against the current clock.
func ParseQuery(s string) (Query, error) { return ParseQueryAt(s, time.Now()) }

// ParseQueryAt parses an expression, taking "now" as an argument so relative
// dates ("after:7d") are testable rather than dependent on when the suite runs.
func ParseQueryAt(s string, now time.Time) (Query, error) {
	q := Query{Raw: strings.TrimSpace(s)}
	for _, field := range splitFields(s) {
		key, value, ok := strings.Cut(field, ":")
		key = strings.ToLower(key)
		value = strings.Trim(value, `"`)
		if !ok || value == "" || !queryKeys[key] {
			if field = strings.ReplaceAll(field, `"`, ""); field != "" {
				q.Terms = append(q.Terms, field)
			}
			continue
		}
		switch key {
		case "cli":
			q.CLI = append(q.CLI, strings.ToLower(value))
		case "project":
			q.Project = append(q.Project, Fold(value))
		case "path":
			q.Path = append(q.Path, Fold(value))
		case "branch":
			q.Branch = append(q.Branch, Fold(value))
		case "model":
			q.Model = append(q.Model, Fold(value))
		case "after", "before":
			t, day, err := parseWhen(value, now)
			if err != nil {
				return q, fmt.Errorf("%s:%s — %w", key, value, err)
			}
			if key == "after" {
				q.After = t
			} else {
				if day {
					// Inclusive of the whole day named, not only its first instant.
					t = t.AddDate(0, 0, 1).Add(-time.Nanosecond)
				}
				q.Before = t
			}
		}
	}
	return q, nil
}

// splitFields splits on whitespace but keeps a double-quoted value together, so
// project:"my dir" survives.
func splitFields(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case (r == ' ' || r == '\t') && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// parseWhen accepts an absolute date, a named day, or a duration back from now
// ("7d", "24h"), because "what did I do this week" is the common question.
// day reports that v named a whole day, returned as its first instant.
func parseWhen(v string, now time.Time) (t time.Time, day bool, err error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()), true, nil
	case "yesterday":
		d := now.AddDate(0, 0, -1)
		return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, now.Location()), true, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", v, now.Location()); err == nil {
		return t, true, nil
	}
	// Bare day counts are the shorthand people reach for; time.ParseDuration
	// has no day unit, so "7d" is handled here.
	if strings.HasSuffix(v, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil && n >= 0 {
			return now.AddDate(0, 0, -n), false, nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return now.Add(-d), false, nil
	}
	return time.Time{}, false, fmt.Errorf("not a date (2026-08-01), a day (today, yesterday) or an age (7d, 24h)")
}

// Empty reports that the query asks for nothing at all.
func (q Query) Empty() bool {
	return len(q.Terms) == 0 && !q.HasFilters()
}

// HasFilters reports whether any field filter is set.
func (q Query) HasFilters() bool {
	return len(q.CLI) > 0 || len(q.Project) > 0 || len(q.Path) > 0 ||
		len(q.Branch) > 0 || len(q.Model) > 0 || !q.After.IsZero() || !q.Before.IsZero()
}

// TermText is the free-text part, rejoined — what the fuzzy matcher and the
// index tokenizer consume.
func (q Query) TermText() string { return strings.Join(q.Terms, " ") }

func matchAny(want []string, got string) bool {
	if len(want) == 0 {
		return true
	}
	got = Fold(got)
	for _, w := range want {
		if strings.Contains(got, w) {
			return true
		}
	}
	return false
}

// MatchesSession applies the field filters to a session. Free text is left to
// the caller, which fuzzy-matches it or runs it through the index.
func (q Query) MatchesSession(s adapter.Session) bool {
	if !matchAny(q.CLI, s.CLI) ||
		!matchAny(q.Path, s.Cwd) ||
		!matchAny(q.Branch, s.Branch) ||
		!matchAny(q.Model, s.Model) {
		return false
	}
	if len(q.Project) > 0 && !matchAny(q.Project, projectOf(s.Cwd)) {
		return false
	}
	return q.matchesTime(s.LastActiveAt)
}

// MatchesDoc applies the field filters to an indexed document.
func (q Query) MatchesDoc(d Doc) bool {
	if !matchAny(q.CLI, d.CLI) ||
		!matchAny(q.Path, d.Cwd) ||
		!matchAny(q.Branch, d.Branch) ||
		!matchAny(q.Model, d.Model) {
		return false
	}
	if len(q.Project) > 0 && !matchAny(q.Project, projectOf(d.Cwd)) {
		return false
	}
	return q.matchesTime(d.LastActiveAt)
}

// matchesTime treats both bounds as inclusive. A session with no recorded time
// cannot satisfy a date filter, so it is excluded rather than let through.
func (q Query) matchesTime(at time.Time) bool {
	if q.After.IsZero() && q.Before.IsZero() {
		return true
	}
	if at.IsZero() {
		return false
	}
	if !q.After.IsZero() && at.Before(q.After) {
		return false
	}
	if !q.Before.IsZero() && at.After(q.Before) {
		return false
	}
	return true
}

// projectOf is the last element of a working directory, which is what people
// call the project.
func projectOf(cwd string) string {
	if cwd == "" {
		return ""
	}
	cwd = strings.TrimRight(cwd, "/")
	if i := strings.LastIndex(cwd, "/"); i >= 0 {
		return cwd[i+1:]
	}
	return cwd
}

// Describe renders the active filters for a status line, so the bar says what
// is being applied rather than echoing what was typed.
func (q Query) Describe() string {
	var parts []string
	add := func(label string, vals []string) {
		if len(vals) > 0 {
			parts = append(parts, label+" "+strings.Join(vals, "/"))
		}
	}
	add("", q.CLI)
	add("in", q.Project)
	add("under", q.Path)
	add("on", q.Branch)
	add("model", q.Model)
	if !q.After.IsZero() {
		parts = append(parts, "since "+q.After.Format("Jan 2"))
	}
	if !q.Before.IsZero() {
		parts = append(parts, "until "+q.Before.Format("Jan 2"))
	}
	sort.Strings(parts)
	if t := q.TermText(); t != "" {
		parts = append([]string{strconv.Quote(t)}, parts...)
	}
	return strings.Join(parts, " · ")
}

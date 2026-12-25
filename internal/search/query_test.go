// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// now is fixed so relative dates are deterministic rather than depending on
// when the suite happens to run.
var queryNow = time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

func TestParseQuerySplitsTermsFromFilters(t *testing.T) {
	q, err := ParseQueryAt(`unicode parser cli:claude branch:main`, queryNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := q.TermText(); got != "unicode parser" {
		t.Errorf("terms = %q, want %q", got, "unicode parser")
	}
	if len(q.CLI) != 1 || q.CLI[0] != "claude" {
		t.Errorf("CLI = %v", q.CLI)
	}
	if len(q.Branch) != 1 || q.Branch[0] != "main" {
		t.Errorf("Branch = %v", q.Branch)
	}
}

// An unrecognised prefix has to stay free text, or every URL and every "TODO:"
// in a transcript becomes a filter for a key nobody defined.
func TestParseQueryLeavesUnknownPrefixesAsText(t *testing.T) {
	for _, raw := range []string{"https://example.com/x", "TODO:fix", "note:something"} {
		q, err := ParseQueryAt(raw, queryNow)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if q.TermText() != raw {
			t.Errorf("%q became %+v, want it kept as free text", raw, q)
		}
		if q.HasFilters() {
			t.Errorf("%q set a filter", raw)
		}
	}
}

func TestParseQueryKeepsQuotedValuesTogether(t *testing.T) {
	q, err := ParseQueryAt(`project:"my dir" fix`, queryNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Project) != 1 || q.Project[0] != "my dir" {
		t.Errorf("Project = %v, want [my dir]", q.Project)
	}
	if q.TermText() != "fix" {
		t.Errorf("terms = %q, want %q", q.TermText(), "fix")
	}
}

func TestParseQueryDates(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want time.Time
	}{
		{"after:2026-08-01", time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)},
		{"after:today", time.Date(2026, 8, 7, 0, 0, 0, 0, time.UTC)},
		{"after:yesterday", time.Date(2026, 8, 6, 0, 0, 0, 0, time.UTC)},
		{"after:7d", queryNow.AddDate(0, 0, -7)},
		{"after:24h", queryNow.Add(-24 * time.Hour)},
	} {
		q, err := ParseQueryAt(tc.in, queryNow)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if !q.After.Equal(tc.want) {
			t.Errorf("%q → After %v, want %v", tc.in, q.After, tc.want)
		}
	}
}

func TestParseQueryRejectsNonsenseDates(t *testing.T) {
	if _, err := ParseQueryAt("after:tuesdayish", queryNow); err == nil {
		t.Error("a bad date was accepted silently")
	}
}

func TestQueryFiltersAndAcrossKeysOrWithin(t *testing.T) {
	q, err := ParseQueryAt("cli:claude cli:codex branch:main", queryNow)
	if err != nil {
		t.Fatal(err)
	}
	claudeMain := adapter.Session{CLI: "claude", Branch: "main", LastActiveAt: queryNow}
	codexMain := adapter.Session{CLI: "codex", Branch: "main", LastActiveAt: queryNow}
	opencodeMain := adapter.Session{CLI: "opencode", Branch: "main", LastActiveAt: queryNow}
	claudeOther := adapter.Session{CLI: "claude", Branch: "feature", LastActiveAt: queryNow}

	if !q.MatchesSession(claudeMain) || !q.MatchesSession(codexMain) {
		t.Error("OR within a key failed: both claude and codex on main should match")
	}
	if q.MatchesSession(opencodeMain) {
		t.Error("a CLI outside the set matched")
	}
	if q.MatchesSession(claudeOther) {
		t.Error("AND across keys failed: the branch filter was ignored")
	}
}

func TestQueryProjectMatchesTheLastPathElement(t *testing.T) {
	q, _ := ParseQueryAt("project:swrm", queryNow)
	if !q.MatchesSession(adapter.Session{Cwd: "/home/user/projects/swrm", LastActiveAt: queryNow}) {
		t.Error("project: did not match the directory name")
	}
	if q.MatchesSession(adapter.Session{Cwd: "/home/user/other", LastActiveAt: queryNow}) {
		t.Error("project: matched an unrelated directory")
	}
}

// A date filter cannot be satisfied by a session with no recorded time, so it
// is excluded rather than let through on a technicality.
func TestQueryDateFilterExcludesUndatedSessions(t *testing.T) {
	q, _ := ParseQueryAt("after:7d", queryNow)
	if q.MatchesSession(adapter.Session{CLI: "claude"}) {
		t.Error("an undated session satisfied a date filter")
	}
}

func TestQueryDescribeNamesTheFiltersNotTheRawInput(t *testing.T) {
	q, _ := ParseQueryAt("cli:codex after:7d unicode", queryNow)
	got := q.Describe()
	for _, want := range []string{"codex", "since", "unicode"} {
		if !strings.Contains(got, want) {
			t.Errorf("Describe() = %q, missing %q", got, want)
		}
	}
}

// "every codex session on main" is a real question, and it has no search terms.
func TestSearchWithOnlyFiltersReturnsMatchesNotNothing(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "content about adapters",
		"b": "content about pricing",
	})
	_ = a
	sessions[0].Branch = "main"
	sessions[1].Branch = "feature"
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}

	q, _ := ParseQueryAt("branch:main", queryNow)
	got := idx.SearchQuery(q, 0)
	if len(got) != 1 {
		t.Fatalf("filter-only search returned %d results, want 1", len(got))
	}
	if got[0].Doc.Branch != "main" {
		t.Errorf("wrong session came back: %+v", got[0].Doc)
	}
}

// "ui" is too short to be indexed, so a filter with only such words finds nothing.
func TestAFilterWithOnlyTooShortWordsFindsNothing(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": "content about adapters"})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	filter := "cli:" + sessions[0].CLI
	if q, _ := ParseQueryAt(filter, queryNow); len(idx.SearchQuery(q, 0)) != 1 {
		t.Fatalf("%s alone does not match the fixture", filter)
	}
	q, _ := ParseQueryAt(filter+" ui", queryNow)
	if got, total := idx.SearchQueryTotal(q, 0); len(got) != 0 || total != 0 {
		t.Errorf("%q returned %d results of %d", filter+" ui", len(got), total)
	}
}

// A filter must narrow a term search too, not be silently dropped.
func TestSearchAppliesFiltersToTermMatches(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "shared content about adapters",
		"b": "shared content about adapters",
	})
	_ = a
	sessions[0].Branch = "main"
	sessions[1].Branch = "feature"
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}

	if got := idx.Search("adapters", 0); len(got) != 2 {
		t.Fatalf("unfiltered search returned %d, want 2", len(got))
	}
	q, _ := ParseQueryAt("adapters branch:main", queryNow)
	got := idx.SearchQuery(q, 0)
	if len(got) != 1 {
		t.Errorf("filtered search returned %d results, want 1", len(got))
	}
}

// before: names a day the session may fall anywhere in, so a one-day range is
// that whole day.
func TestBeforeADayIncludesTheWholeDay(t *testing.T) {
	q, err := ParseQueryAt(`after:2026-08-05 before:2026-08-05`, queryNow)
	if err != nil {
		t.Fatal(err)
	}
	if !q.matchesTime(time.Date(2026, 8, 5, 18, 0, 0, 0, time.UTC)) {
		t.Error("an evening session fell outside after:D before:D")
	}
	if q.matchesTime(time.Date(2026, 8, 6, 0, 0, 0, 0, time.UTC)) {
		t.Error("the next day matched before:D")
	}
	q, _ = ParseQueryAt(`before:24h`, queryNow)
	if q.matchesTime(queryNow) {
		t.Error("before:24h stretched to the end of a day")
	}
}

func TestEmptyQuotedFilterIsFreeText(t *testing.T) {
	q, err := ParseQueryAt(`cli:"" foo`, queryNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.CLI) != 0 {
		t.Errorf("cli:\"\" became a match-everything filter: %q", q.CLI)
	}
}

func TestQuotedFreeTextLosesItsQuotes(t *testing.T) {
	q, err := ParseQueryAt(`"hello" foo:"bar"`, queryNow)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(q.Terms, []string{"hello", "foo:bar"}) {
		t.Errorf("Terms = %q", q.Terms)
	}
}

func TestFilterValuesFoldDiacritics(t *testing.T) {
	q, err := ParseQueryAt(`project:ZOLW branch:feat/zażółć`, queryNow)
	if err != nil {
		t.Fatal(err)
	}
	s := adapter.Session{Cwd: "/home/u/żółw", Branch: "feat/zazolc"}
	if !q.MatchesSession(s) {
		t.Error("project:zolw missed ~/żółw")
	}
	q2, _ := ParseQueryAt(`project:żółw`, queryNow)
	if !q2.MatchesDoc(Doc{Cwd: "/home/u/zolw"}) {
		t.Error("project:żółw missed /zolw")
	}
}

func TestParseWhenRejectsNegativeAges(t *testing.T) {
	for _, v := range []string{"after:-3d", "before:-2h", "after:-1h30m"} {
		if _, err := ParseQueryAt(v, queryNow); err == nil || !strings.Contains(err.Error(), "not a date") {
			t.Errorf("%s: err = %v, want a \"not a date\" error", v, err)
		}
	}
}

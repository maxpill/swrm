// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"context"
	"testing"
	"time"
)

func TestFoldKeepsRuneCount(t *testing.T) {
	for in, want := range map[string]string{
		"Usuń ŁÓDŹ żółć": "usun lodz zolc",
		"Café Ñandú":     "cafe nandu",
		"ǆ ß 日本":         "ǆ ß 日本",
	} {
		got := Fold(in)
		if got != want || len([]rune(got)) != len([]rune(in)) {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchFoldsDiacriticsBothWays(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"a": "proszę usuń ten plik",
		"b": "please usun the file",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"usun", "usuń", "USUŃ"} {
		if got := idx.Search(q, 10); len(got) != 2 {
			t.Errorf("search(%q) found %d, want 2", q, len(got))
		}
	}
	ex := Excerpt("proszę Usuń ten plik", []string{"usun"}, 40)
	if ex.Empty() || len(ex.Spans) != 1 || ex.Spans[0] != [2]int{7, 11} {
		t.Errorf("excerpt = %+v, want one span over the folded hit", ex)
	}
}

func TestEqualScoresPreferNewest(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": "shared words here", "b": "shared words here"})
	sessions[0].LastActiveAt = time.Unix(100, 0)
	sessions[1].LastActiveAt = time.Unix(200, 0)
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	got, total := idx.SearchQueryTotal(mustQuery(t, "shared"), 1)
	if total != 2 || len(got) != 1 || got[0].Doc.SessionID != "b" {
		t.Errorf("got %+v total %d, want newest b and total 2", got, total)
	}
}

func mustQuery(t *testing.T, s string) Query {
	t.Helper()
	q, err := ParseQuery(s)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

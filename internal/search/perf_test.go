// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func indexMTime(t *testing.T) time.Time {
	t.Helper()
	st, err := os.Stat(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	return st.ModTime()
}

func TestUpdateWritesOnlyWhatChanged(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "content about adapters",
		"b": "content about pricing",
	})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(indexPath(), past, past); err != nil {
		t.Fatal(err)
	}

	idx, stats, err := Update(context.Background(), sessions)
	if err != nil || stats.Indexed != 0 || stats.Docs != 2 || stats.Tokens == 0 {
		t.Fatalf("unchanged update: stats %+v, err %v", stats, err)
	}
	if !indexMTime(t).Equal(past) {
		t.Fatal("an unchanged index was written again")
	}
	if got := idx.Search("adapters", 10); len(got) != 1 {
		t.Fatalf("the returned index cannot search: %+v", got)
	}

	renamed := slices.Clone(sessions)
	renamed[0].Title = "renamed"
	if _, _, err := Update(context.Background(), renamed); err != nil {
		t.Fatal(err)
	}
	if indexMTime(t).Equal(past) {
		t.Error("a refreshed title was not saved")
	}

	if err := os.Chtimes(indexPath(), past, past); err != nil {
		t.Fatal(err)
	}
	if _, stats, _ := Update(context.Background(), renamed[:1]); stats.Dropped != 1 || indexMTime(t).Equal(past) {
		t.Errorf("a dropped session was not saved: %+v", stats)
	}

	a.bodies["a"] = "rewritten about telemetry"
	renamed[0].Fingerprint = "fp-a-v2"
	if err := os.Chtimes(indexPath(), past, past); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Update(context.Background(), renamed[:1]); err != nil || indexMTime(t).Equal(past) {
		t.Errorf("a re-indexed transcript was not saved: %v", err)
	}
}

func TestUpdatePostingsStaySortedWhenCarriedDocsMove(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"a": "shared word alpha",
		"b": "shared word bravo",
		"c": "shared word charlie",
	})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(sessions)
	sessions[0].Title = "renamed, so the index is rebuilt"
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	for tok, posting := range idx.Postings {
		if !slices.IsSorted(posting) {
			t.Fatalf("postings of %q are not sorted: %v", tok, posting)
		}
	}
}

// gateAdapter holds each transcript read until another one is in flight, so a
// serial reader would stall.
type gateAdapter struct {
	*textAdapter
	inFlight, peak atomic.Int64
}

func (g *gateAdapter) Transcript(ctx context.Context, s adapter.Session) (string, error) {
	n := g.inFlight.Add(1)
	defer g.inFlight.Add(-1)
	for p := g.peak.Load(); n > p && !g.peak.CompareAndSwap(p, n); p = g.peak.Load() {
	}
	deadline := time.After(2 * time.Second)
	for g.inFlight.Load() < 2 {
		select {
		case <-deadline:
			return g.textAdapter.Transcript(ctx, s)
		case <-time.After(time.Millisecond):
		}
	}
	return g.textAdapter.Transcript(ctx, s)
}

func snippetResults(sessions []adapter.Session) []Result {
	out := make([]Result, len(sessions))
	for i, s := range sessions {
		out[i] = Result{Doc: Doc{CLI: s.CLI, SessionID: s.ID, SourcePath: s.SourcePath}}
	}
	return out
}

func TestSnippetsReadTranscriptsConcurrentlyInOrder(t *testing.T) {
	base, sessions := setup(t, map[string]string{
		"a": "the unicode parser, first",
		"b": "the unicode parser, second",
		"c": "the unicode parser, third",
		"d": "no match in this one",
	})
	g := &gateAdapter{textAdapter: base}
	adapter.Reset([]adapter.Adapter{g})
	q, _ := ParseQuery("unicode")

	got := Snippets(context.Background(), snippetResults(sessions), q, 0)
	if g.peak.Load() < 2 {
		t.Fatalf("transcripts were read one at a time (peak %d)", g.peak.Load())
	}
	for i, want := range []string{"first", "second", "third", ""} {
		if got[i].Doc.SessionID != sessions[i].ID {
			t.Fatalf("result %d is %s: order was not kept", i, got[i].Doc.SessionID)
		}
		if (want == "") != (got[i].Snippet == "") || want != "" && !strings.Contains(got[i].Snippet, want) {
			t.Errorf("snippet %d = %q, want it to mention %q", i, got[i].Snippet, want)
		}
	}
}

func TestSnippetsStopWhenTheContextIsCancelled(t *testing.T) {
	a, sessions := setup(t, map[string]string{"a": "the unicode parser", "b": "the unicode parser"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	q, _ := ParseQuery("unicode")
	got := Snippets(ctx, snippetResults(sessions), q, 0)
	if a.reads.Load() != 0 || got[0].Snippet != "" {
		t.Fatalf("read %d transcripts after cancellation", a.reads.Load())
	}
}

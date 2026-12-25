// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
)

// textAdapter is a minimal adapter whose transcripts come from a map, so the
// index can be tested without any CLI's file format.
type textAdapter struct {
	id     string
	bodies map[string]string
	// Update parses transcripts concurrently, so the fixture's own counter
	// has to be atomic.
	reads atomic.Int64
}

func (a *textAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: a.id, DisplayName: a.id, Binary: a.id}
}
func (a *textAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{}, nil
}
func (a *textAdapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{LocalSessionEnumeration: true, IndexableTranscript: true}
}
func (a *textAdapter) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	return nil, nil
}
func (a *textAdapter) Preview(context.Context, adapter.Session, int) (string, error) {
	return "", nil
}
func (a *textAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}
func (a *textAdapter) InitialPromptArgs(string) ([]string, error) {
	return nil, adapter.ErrNotSupported
}
func (a *textAdapter) Transcript(_ context.Context, s adapter.Session) (string, error) {
	a.reads.Add(1)
	body, ok := a.bodies[s.ID]
	if !ok {
		return "", os.ErrNotExist
	}
	if body == panicBody {
		panic("parser bug")
	}
	return body, nil
}
func (a *textAdapter) ResumeCommand(adapter.Session) (process.Spec, error) {
	return process.Spec{}, nil
}
func (a *textAdapter) ResumeLatestCommand(string) (process.Spec, error) {
	return process.Spec{}, nil
}
func (a *textAdapter) LaunchCommand(string, []string) (process.Spec, error) {
	return process.Spec{}, nil
}
func (a *textAdapter) ConfigTargets() adapter.ConfigTargets { return adapter.ConfigTargets{} }
func (a *textAdapter) Descriptor() adapter.Descriptor       { return adapter.Descriptor{} }
func (a *textAdapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}
func (a *textAdapter) Delete(context.Context, adapter.Session) error { return adapter.ErrNotSupported }
func (a *textAdapter) SessionFiles(adapter.Session) []string         { return nil }

// panicBody makes Transcript panic, as a parser bug would.
const panicBody = "PANIC"

// setup registers a fixture adapter and isolates the cache.
func setup(t *testing.T, bodies map[string]string) (*textAdapter, []adapter.Session) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())

	a := &textAdapter{id: "fixt", bodies: bodies}
	saved := adapter.All()
	adapter.Register(a)
	t.Cleanup(func() { adapter.Reset(saved) })

	sessions := make([]adapter.Session, 0, len(bodies))
	for _, id := range slices.Sorted(mapKeys(bodies)) {
		sessions = append(sessions, adapter.Session{
			CLI: "fixt", ID: id, Title: "session " + id,
			SourcePath: filepath.Join("/tmp", id), Fingerprint: "fp-" + id,
		})
	}
	return a, sessions
}

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func TestSearchFindsSessionsByContent(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"a": "we refactored the adapter layer and fixed the pricing table",
		"b": "wdróż kanarka do appki z filtrami",
		"c": "completely unrelated notes about gardening",
	})
	idx, stats, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Indexed != 3 {
		t.Fatalf("indexed %d, want 3", stats.Indexed)
	}

	got := idx.Search("pricing", 10)
	if len(got) != 1 || got[0].Doc.SessionID != "a" {
		t.Errorf("search(pricing) = %+v", got)
	}

	// Non-ASCII must tokenize like anything else.
	if got := idx.Search("kanarka", 10); len(got) != 1 || got[0].Doc.SessionID != "b" {
		t.Errorf("search(kanarka) = %+v", got)
	}
}

// Multi-word queries are AND, not OR — otherwise every common word drowns
// the result you wanted.
func TestSearchRequiresEveryTerm(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"both": "the adapter layer handles pricing",
		"one":  "the adapter layer handles sessions",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	got := idx.Search("adapter pricing", 10)
	if len(got) != 1 || got[0].Doc.SessionID != "both" {
		t.Errorf("got %+v, want only the session containing both terms", got)
	}
}

// Typing "adapt" must find "adapter" before you finish the word.
func TestSearchMatchesTrailingPrefix(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": "the adapter layer"})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if got := idx.Search("adapt", 10); len(got) != 1 {
		t.Errorf("prefix search found %d, want 1", len(got))
	}
}

// A query of only stopword-length tokens must return nothing, not everything.
func TestSearchIgnoresTooShortQueries(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": "the adapter layer"})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "a", "to", "  ", "!!"} {
		if got := idx.Search(q, 10); len(got) != 0 {
			t.Errorf("search(%q) returned %d results", q, len(got))
		}
	}
}

// The incremental path is the whole reason this is usable on 1GB of
// transcripts: an unchanged session must not be re-read.
func TestUpdateSkipsUnchangedTranscripts(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "first session about adapters",
		"b": "second session about pricing",
	})
	if _, stats, err := Update(context.Background(), sessions); err != nil || stats.Indexed != 2 {
		t.Fatalf("cold: indexed=%d err=%v", stats.Indexed, err)
	}
	a.reads.Store(0)

	idx, stats, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.reads.Load(); got != 0 {
		t.Errorf("re-read %d transcripts on a warm update, want 0", got)
	}
	if stats.Skipped != 2 || stats.Indexed != 0 {
		t.Errorf("stats = %+v, want 2 skipped", stats)
	}
	// And the carried-over postings must still work.
	if got := idx.Search("adapters", 10); len(got) != 1 {
		t.Errorf("warm index lost postings: %+v", got)
	}
}

func TestUpdateReindexesChangedTranscript(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "original content about adapters",
		"b": "untouched content about pricing",
	})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}

	a.bodies["a"] = "rewritten content about telemetry"
	sessions[0].Fingerprint = "fp-a-v2"
	a.reads.Store(0)

	idx, stats, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.reads.Load(); got != 1 {
		t.Errorf("read %d transcripts, want 1", got)
	}
	if stats.Indexed != 1 || stats.Skipped != 1 {
		t.Errorf("stats = %+v", stats)
	}
	if got := idx.Search("telemetry", 10); len(got) != 1 {
		t.Error("new content not searchable")
	}
	if got := idx.Search("adapters", 10); len(got) != 0 {
		t.Errorf("stale postings survived: %+v", got)
	}
}

func TestUpdateSkipsAdaptersWithoutTranscripts(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })

	_, _, err := Update(context.Background(), []adapter.Session{
		{CLI: "nonexistent", ID: "x", SourcePath: "/tmp/x"},
	})
	if err != nil {
		t.Fatalf("an unknown adapter should be skipped, not fail: %v", err)
	}
}

func TestIndexRoundTripsThroughDisk(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": "searchable content here"})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}
	reloaded := Load()
	if len(reloaded.Docs) != 1 {
		t.Fatalf("reloaded %d docs", len(reloaded.Docs))
	}
	if got := reloaded.Search("searchable", 10); len(got) != 1 {
		t.Error("reloaded index cannot search")
	}
}

func TestLoadRejectsGarbageAndOldVersions(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(indexPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexPath(), []byte("not gob"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := Load()
	if idx == nil || len(idx.Docs) != 0 || idx.Postings == nil {
		t.Error("a corrupt index must degrade to an empty usable one")
	}
}

func TestTokenizeBounds(t *testing.T) {
	tokens := Tokenize("go to the adapter " + longWord(50) + " CamelCase 42 x9")
	for tok := range tokens {
		if len(tok) < minTokenLen || len(tok) > maxTokenLen {
			t.Errorf("token %q is outside [%d,%d]", tok, minTokenLen, maxTokenLen)
		}
		if tok != stringsToLower(tok) {
			t.Errorf("token %q is not lowercased", tok)
		}
	}
	if _, ok := tokens["adapter"]; !ok {
		t.Error("dropped a normal word")
	}
	if _, ok := tokens["camelcase"]; !ok {
		t.Error("CamelCase not folded")
	}
	if _, ok := tokens[longWord(50)]; ok {
		t.Error("kept an over-long token — base64 blobs would bloat the index")
	}
}

func longWord(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'x'
	}
	return string(b)
}

func stringsToLower(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + 32
		}
	}
	return string(out)
}

func BenchmarkTokenize(b *testing.B) {
	text := ""
	for i := range 2000 {
		text += fmt.Sprintf("word%d the adapter layer handles pricing and sessions ", i)
	}
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		Tokenize(text)
	}
}

func BenchmarkSearch(b *testing.B) {
	b.Setenv("SWRM_HOME", b.TempDir())
	bodies := map[string]string{}
	for i := range 300 {
		bodies[fmt.Sprintf("s%03d", i)] = fmt.Sprintf(
			"session %d discussing the adapter layer pricing table and session cache behaviour", i)
	}
	a := &textAdapter{id: "fixt", bodies: bodies}
	saved := adapter.All()
	adapter.Register(a)
	defer adapter.Reset(saved)

	var sessions []adapter.Session
	for id := range bodies {
		sessions = append(sessions, adapter.Session{
			CLI: "fixt", ID: id, SourcePath: "/tmp/" + id, Fingerprint: "fp",
		})
	}
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		idx.Search("adapter pricing", 20)
	}
}

// Dropped means "gone from disk": a document the old index held and the new one does not.
func TestUpdateDroppedCountsOnlyVanishedSessions(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "content about adapters",
		"b": "content about pricing",
	})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}

	// Re-index one, leave the other unchanged, drop nothing.
	a.bodies["a"] = "rewritten content about telemetry"
	sessions[0].Fingerprint = "fp-a-v2"
	_, stats, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Dropped != 0 {
		t.Errorf("Dropped = %d after re-indexing one and skipping one, want 0", stats.Dropped)
	}

	// Now one genuinely goes away.
	_, stats, err = Update(context.Background(), sessions[:1])
	if err != nil {
		t.Fatal(err)
	}
	if stats.Dropped != 1 {
		t.Errorf("Dropped = %d after removing one session, want 1", stats.Dropped)
	}
}

func TestTokenizeCountsRunesNotBytes(t *testing.T) {
	long := strings.Repeat("ж", 30) // 60 bytes, 30 runes
	tokens := Tokenize("日本 żółć " + long)
	if _, ok := tokens["日本"]; ok {
		t.Error("a two-rune word passed the minimum length because it is six bytes")
	}
	for _, want := range []string{"zolc", long} {
		if _, ok := tokens[want]; !ok {
			t.Errorf("token %q was dropped", want)
		}
	}
}

func TestSaveLeavesNoTempFilesAndSurvivesConcurrentWriters(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	idx := newIndex()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := idx.Save(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	entries, err := os.ReadDir(config.CacheDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "search.gob" {
		t.Errorf("cache dir holds %d entries after saving, want only search.gob", len(entries))
	}
}

func TestSearchExactTermStillMatchesLongerWords(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"a": "the plan was approved",
		"b": "planning the migration",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if got := idx.Search("plan", 10); len(got) != 2 {
		t.Errorf("search(plan) found %d, want 2 (exact and prefix)", len(got))
	}
}

func TestUpdateKeepsOldDocWhenTranscriptReadFails(t *testing.T) {
	a, sessions := setup(t, map[string]string{
		"a": "original content about adapters",
		"b": "untouched content about pricing",
	})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}
	delete(a.bodies, "a")
	sessions[0].Fingerprint = "fp-a-v2"

	idx, stats, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failures != 1 || stats.Dropped != 0 {
		t.Errorf("stats = %+v, want 1 failure and nothing dropped", stats)
	}
	got := idx.Search("adapters", 10)
	if len(got) != 1 || got[0].Doc.Fingerprint != "fp-a" {
		t.Fatalf("failed read lost the old doc or took the new fingerprint: %+v", got)
	}
	if len(idx.Search("pricing", 10)) != 1 {
		t.Error("carried doc lost its postings")
	}
}

func TestUpdateRefreshesCarriedSourcePath(t *testing.T) {
	_, sessions := setup(t, map[string]string{"a": "content about adapters"})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}
	sessions[0].SourcePath = "/tmp/moved/a"
	idx, stats, err := Update(context.Background(), sessions)
	if err != nil || stats.Skipped != 1 {
		t.Fatalf("stats = %+v err = %v, want the doc carried over", stats, err)
	}
	if got := idx.Docs[0].SourcePath; got != "/tmp/moved/a" {
		t.Errorf("carried doc kept SourcePath %q", got)
	}
	if got := Load().Docs[0].SourcePath; got != "/tmp/moved/a" {
		t.Errorf("saved index kept SourcePath %q", got)
	}
}

func searchIDs(idx *Index, q string) []string {
	var ids []string
	for _, r := range idx.Search(q, 0) {
		ids = append(ids, r.Doc.SessionID)
	}
	slices.Sort(ids)
	return ids
}

// An identifier is one token: TOOL_M4_OK must not match a session that only mentions a tool.
func TestSearchMatchesAnIdentifierWhole(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"lit":     "the probe printed TOOL_M4_OK and exited",
		"words":   "a tool, the m4 chip, ok",
		"toolbar": "the toolbar and tooling",
		"other":   "tool_m4_fail was printed",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]string{
		"TOOL_M4_OK": {"lit"},
		"tool_m4":    {"lit", "other"}, // still being typed: a prefix
		"tool":       {"lit", "other", "toolbar", "words"},
	} {
		if got := searchIDs(idx, q); !slices.Equal(got, want) {
			t.Errorf("search(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestSearchMatchesDottedAndDashedNames(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"file":  "edited internal/search/index.go today",
		"prose": "the index is written in go",
		"flag":  "pass --dry-run first",
		"words": "a dry run",
		"pl":    "plik usuń_stare.txt",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]string{
		"index.go":       {"file"},
		"dry-run":        {"flag"},
		"--dry-run":      {"flag"},
		"usun_stare.txt": {"pl"},
	} {
		if got := searchIDs(idx, q); !slices.Equal(got, want) {
			t.Errorf("search(%q) = %v, want %v", q, got, want)
		}
	}
}

// Every word stays a prefix, not only the one being typed: Polish inflects,
// and "napraw błąd" asks for the sessions that say naprawiłem błąd.
func TestSearchMatchesInflectedWordsAnywhereInTheQuery(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"pl":    "naprawiłem błąd w parserze",
		"other": "napisałem test",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(idx, "napraw błąd"); !slices.Equal(got, []string{"pl"}) {
		t.Errorf("search(napraw błąd) = %v, want [pl]", got)
	}
}

// An identifier reached through a dotted path is still that identifier:
// process.env.SWRM_HOME must turn up for SWRM_HOME.
func TestSearchFindsAnIdentifierInsideALongerOne(t *testing.T) {
	_, sessions := setup(t, map[string]string{
		"env":  "read process.env.SWRM_HOME first",
		"attr": "set self.max_tokens to 10",
	})
	idx, _, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]string{
		"SWRM_HOME":        {"env"},
		"max_tokens again": {},
		"max_tokens":       {"attr"},
		"env.swrm_home":    {"env"},
	} {
		if got := searchIDs(idx, q); !slices.Equal(got, want) && (len(got) > 0 || len(want) > 0) {
			t.Errorf("search(%q) = %v, want %v", q, got, want)
		}
	}
}

// A parser panic is a failed read: the doc is kept.
func TestUpdateSurvivesTranscriptPanic(t *testing.T) {
	a, sessions := setup(t, map[string]string{"a": "the pricing table", "b": "gardening notes"})
	if _, _, err := Update(context.Background(), sessions); err != nil {
		t.Fatal(err)
	}
	a.bodies["a"] = panicBody
	sessions[0].Fingerprint = "fp-changed"
	idx, stats, err := Update(context.Background(), sessions)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failures != 1 {
		t.Errorf("failures = %d, want the panic counted as one", stats.Failures)
	}
	if got := idx.Search("pricing", 10); len(got) != 1 {
		t.Errorf("doc whose read panicked was dropped: %v", got)
	}
}

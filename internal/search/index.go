// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package search provides full-text search across session transcripts.
//
// The index is inverted (token → the sessions containing it) and built
// incrementally against the same mtime+size fingerprints the session scanner
// uses, so a rebuild only reads transcripts that actually changed. It indexes
// conversation text via Adapter.Transcript, not raw JSON: tool payloads are
// most of the bytes and almost none of the signal.
package search

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

// indexVersion invalidates the whole index when the format or tokenizer changes.
// It is derived data — discarding it costs one rebuild.
// Bump it whenever what gets indexed or how tokens are made changes.
const indexVersion = 12

const (
	// minTokenLen drops "a"/"is"/"to", which match everything and cost the
	// most postings.
	minTokenLen = 3
	// maxTokenLen keeps base64 blobs, minified JS and long hashes out of the
	// index; nobody searches for them and they dominate the token table.
	maxTokenLen = 40
	// maxTokensPerDoc bounds a single pathological transcript.
	maxTokensPerDoc = 60000
	// maxIdentRunes drops joined identifiers longer than this outright: a
	// dotted chain that long is a blob, not a name.
	maxIdentRunes = 256
)

// Doc is one indexed session. Branch, Model and LastActiveAt are carried here
// rather than joined from the session cache at query time, so a filtered
// search needs nothing but the index.
type Doc struct {
	CLI          string
	SessionID    string
	Title        string
	Cwd          string
	SourcePath   string
	Fingerprint  string
	Branch       string
	Model        string
	LastActiveAt time.Time
}

// Key matches session.Key so results can be joined back to the session list.
func (d Doc) Key() string { return d.CLI + "/" + d.SessionID }

// Index is the persisted inverted index.
type Index struct {
	Version  int
	Docs     []Doc
	Postings map[string][]uint32 // token → sorted doc indices

	mu sync.RWMutex
}

// Result is one hit, ranked. Snippet and Match are empty until Snippets fills
// them: producing an excerpt needs the transcript, and Search does no I/O.
type Result struct {
	Doc     Doc
	Score   int
	Snippet string
	Match   Match
}

func indexPath() string { return filepath.Join(config.CacheDir(), "search.gob") }

func newIndex() *Index {
	return &Index{Version: indexVersion, Postings: map[string][]uint32{}}
}

// Load reads the index from disk, returning an empty one when it is missing,
// unreadable, or written by an older version.
func Load() *Index {
	f, err := os.Open(indexPath())
	if err != nil {
		return newIndex()
	}
	defer func() { _ = f.Close() }()

	var idx Index
	if err := gob.NewDecoder(f).Decode(&idx); err != nil {
		return newIndex()
	}
	if idx.Version != indexVersion || idx.Postings == nil {
		return newIndex()
	}
	return &idx
}

// Save writes the index atomically.
func (idx *Index) Save() error {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	if err := os.MkdirAll(config.CacheDir(), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(idx); err != nil {
		return err
	}
	return config.WriteFileAtomic(indexPath(), buf.Bytes(), 0o600)
}

// Stats describes what an update did, for reporting.
type Stats struct {
	Docs     int
	Tokens   int
	Indexed  int // transcripts actually read this run
	Skipped  int // unchanged, served from the existing index
	Dropped  int // gone from disk
	Failures int
}

// Update brings the index in line with the given sessions, reading only the
// transcripts whose fingerprint changed. Sessions whose adapter can't produce
// a transcript are skipped silently — that is a capability, not an error.
func Update(ctx context.Context, sessions []adapter.Session) (*Index, Stats, error) {
	old := Load()
	oldByKey := map[string]int{}
	for i, d := range old.Docs {
		oldByKey[d.Key()] = i
	}

	fresh := newIndex()
	var stats Stats
	var mu sync.Mutex

	type job struct {
		sess adapter.Session
		a    adapter.Adapter
	}
	var jobs []job
	refreshed := false             // a carried doc's metadata moved
	carried := map[uint32]uint32{} // old doc index → fresh doc index
	for _, s := range sessions {
		a, ok := adapter.ByID(s.CLI)
		if !ok || !a.Capabilities().IndexableTranscript || s.SourcePath == "" {
			continue
		}
		// Unchanged: carry the existing postings across untouched.
		if i, seen := oldByKey[s.CLI+"/"+s.ID]; seen &&
			old.Docs[i].Fingerprint == s.Fingerprint && s.Fingerprint != "" {
			// The transcript is unchanged, but its metadata need not be: a
			// rename lives outside the transcript file.
			d := old.Docs[i]
			d.Title, d.Cwd, d.Branch, d.Model, d.LastActiveAt, d.SourcePath = s.Title, s.Cwd, s.Branch, s.Model, s.LastActiveAt, s.SourcePath
			refreshed = refreshed || !d.sameAs(old.Docs[i])
			carried[uint32(i)] = fresh.addDoc(d)
			stats.Skipped++
			continue
		}
		jobs = append(jobs, job{sess: s, a: a})
	}
	// Parsing is the expensive part; the merge below is serial and cheap.
	type parsed struct {
		doc    Doc
		tokens map[string]struct{}
		err    error
	}
	out := make([]parsed, len(jobs))
	sem := make(chan struct{}, scanWorkers())
	var wg sync.WaitGroup
	for i, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, j job) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				// A parser bug is a failed read: the old doc is kept and retried.
				if p := recover(); p != nil {
					out[i] = parsed{err: fmt.Errorf("panic reading %s: %v", j.sess.SourcePath, p)}
				}
			}()
			text, err := j.a.Transcript(ctx, j.sess)
			if err != nil {
				out[i] = parsed{err: err}
				return
			}
			out[i] = parsed{
				doc: Doc{
					CLI: j.sess.CLI, SessionID: j.sess.ID, Title: j.sess.Title,
					Cwd: j.sess.Cwd, SourcePath: j.sess.SourcePath,
					Fingerprint:  j.sess.Fingerprint,
					Branch:       j.sess.Branch,
					Model:        j.sess.Model,
					LastActiveAt: j.sess.LastActiveAt,
				},
				tokens: Tokenize(text),
			}
		}(i, j)
	}
	wg.Wait()

	mu.Lock()
	for i, p := range out {
		if p.err != nil {
			stats.Failures++
			// A read that failed this time says nothing about the content:
			// keep the old entry, under its old fingerprint so it is retried.
			if o, seen := oldByKey[jobs[i].sess.CLI+"/"+jobs[i].sess.ID]; seen {
				carried[uint32(o)] = fresh.addDoc(old.Docs[o])
			}
			continue
		}
		if p.doc.SessionID == "" {
			continue
		}
		docIdx := fresh.addDoc(p.doc)
		for tok := range p.tokens {
			fresh.Postings[tok] = append(fresh.Postings[tok], docIdx)
		}
		stats.Indexed++
	}
	mu.Unlock()

	// Dropped counts the documents of the old index that the new one does not hold.
	freshKeys := make(map[string]struct{}, len(fresh.Docs))
	for _, d := range fresh.Docs {
		freshKeys[d.Key()] = struct{}{}
	}
	for _, d := range old.Docs {
		if _, still := freshKeys[d.Key()]; !still {
			stats.Dropped++
		}
	}
	stats.Docs = len(fresh.Docs)

	// Nothing to write: the old index already says what this one would.
	if stats.Indexed == 0 && stats.Dropped == 0 && !refreshed {
		stats.Tokens = len(old.Postings)
		return old, stats, ctx.Err()
	}

	// One pass over the old postings: a walk per carried doc would be O(docs × tokens × posting length).
	for tok, posting := range old.Postings {
		for _, o := range posting {
			if n, ok := carried[o]; ok {
				fresh.Postings[tok] = append(fresh.Postings[tok], n)
			}
		}
	}

	// Postings must be sorted for the intersection in Search.
	for _, posting := range fresh.Postings {
		slices.Sort(posting)
	}
	stats.Tokens = len(fresh.Postings)

	// A cancelled run is missing every transcript it had not reached; saving
	// it would make them unsearchable until something touched their files.
	if err := ctx.Err(); err != nil {
		return old, stats, err
	}
	if err := fresh.Save(); err != nil {
		return fresh, stats, err
	}
	return fresh, stats, nil
}

// sameAs reports equal docs, comparing times as instants: a time decoded from
// the session cache and one decoded from the index differ in location only.
func (d Doc) sameAs(o Doc) bool {
	if !d.LastActiveAt.Equal(o.LastActiveAt) {
		return false
	}
	d.LastActiveAt, o.LastActiveAt = time.Time{}, time.Time{}
	return d == o
}

func (idx *Index) addDoc(d Doc) uint32 {
	idx.Docs = append(idx.Docs, d)
	return uint32(len(idx.Docs) - 1)
}

// Search returns sessions containing every token in the query, ranked by how
// many query tokens they match and then by title match.
//
// Tokens shorter than minTokenLen are ignored, so "go to x" searches for
// nothing and returns nothing rather than everything.
func (idx *Index) Search(query string, limit int) []Result {
	q, _ := ParseQuery(query)
	return idx.SearchQuery(q, limit)
}

// SearchQuery is Search over an already-parsed expression. A query carrying
// only filters and no free text returns everything those filters match, rather
// than nothing — "show me every codex session on main" is a real question. Words
// too short to be indexed find nothing, with filters or without.
//
// This never does I/O: the TUI calls it from Update, where the iron rule
// applies. Snippets, which do read transcripts, are a separate call.
func (idx *Index) SearchQuery(q Query, limit int) []Result {
	results, _ := idx.SearchQueryTotal(q, limit)
	return results
}

// SearchQueryTotal is SearchQuery that also returns how many sessions matched
// before the limit cut.
func (idx *Index) SearchQueryTotal(q Query, limit int) ([]Result, int) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	terms := make([]string, 0, 4)
	for tok := range Tokenize(q.TermText()) {
		terms = append(terms, tok)
	}
	if len(terms) == 0 {
		if len(q.Terms) > 0 || !q.HasFilters() {
			return nil, 0
		}
		return idx.filterOnly(q, limit)
	}
	sort.Strings(terms) // deterministic ranking for equal scores

	hits := map[uint32]int{}
	for _, term := range terms {
		for _, docIdx := range idx.matching(term) {
			hits[docIdx]++
		}
	}

	results := make([]Result, 0, len(hits))
	for docIdx, score := range hits {
		// Require every term: an AND search is what people expect from a
		// filter box, and OR drowns the useful hits.
		if score < len(terms) || int(docIdx) >= len(idx.Docs) {
			continue
		}
		if !q.MatchesDoc(idx.Docs[docIdx]) {
			continue
		}
		results = append(results, Result{Doc: idx.Docs[docIdx], Score: score})
	}

	lowerQuery := Fold(q.TermText())
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		// A title hit beats a body-only hit.
		ti := strings.Contains(Fold(results[i].Doc.Title), lowerQuery)
		tj := strings.Contains(Fold(results[j].Doc.Title), lowerQuery)
		if ti != tj {
			return ti
		}
		if !results[i].Doc.LastActiveAt.Equal(results[j].Doc.LastActiveAt) {
			return results[i].Doc.LastActiveAt.After(results[j].Doc.LastActiveAt)
		}
		return results[i].Doc.Key() < results[j].Doc.Key()
	})
	total := len(results)
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	return results, total
}

// filterOnly answers a query with filters but no search terms, newest first —
// there is no relevance to rank by, so recency is the only useful order.
func (idx *Index) filterOnly(q Query, limit int) ([]Result, int) {
	results := make([]Result, 0, 16)
	for _, d := range idx.Docs {
		if q.MatchesDoc(d) {
			results = append(results, Result{Doc: d, Score: 1})
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if !results[i].Doc.LastActiveAt.Equal(results[j].Doc.LastActiveAt) {
			return results[i].Doc.LastActiveAt.After(results[j].Doc.LastActiveAt)
		}
		return results[i].Doc.Key() < results[j].Doc.Key()
	})
	total := len(results)
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	return results, total
}

// matching returns postings for a term. Every term is a prefix, not only the
// one being typed: an inflected word (naprawiłem for napraw, tests for test)
// is usually the same request. An identifier is precise through its own
// token (TOOL_M4_OK requires tool_m4_ok…), not through exact fragments.
func (idx *Index) matching(term string) []uint32 {
	var out []uint32
	seen := map[uint32]bool{}
	for tok, posting := range idx.Postings {
		if !strings.HasPrefix(tok, term) {
			continue
		}
		for _, d := range posting {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// isJoiner joins letter-and-digit runs into one identifier: snake_case,
// kebab-case, index.go, 1.2.3.
func isJoiner(r rune) bool { return r == '_' || r == '-' || r == '.' }

// tokens yields, in order, each run of letters and digits and each identifier
// such runs form joined by single joiners, folded and within the length
// bounds: TOOL_M4_OK yields tool and tool_m4_ok (m4 and ok are too short on
// their own). What follows each dot is yielded too, so SWRM_HOME is found
// inside process.env.SWRM_HOME.
func tokens(text string) iter.Seq[string] {
	return func(yield func(string) bool) {
		// Reused: a string is made only for a token yielded.
		var word, ident []byte
		var starts []int // byte offset of each run in ident
		var runeStarts []int
		wordN, identN := 0, 0
		var joiner rune
		flushWord := func() bool {
			ok := wordN < minTokenLen || wordN > maxTokenLen || yield(string(word))
			word, wordN = word[:0], 0
			return ok
		}
		flushIdent := func() bool {
			ok := true
			if identN <= maxIdentRunes {
				for i := 0; ok && i < len(starts)-1; i++ {
					if i > 0 && ident[starts[i]-1] != '.' {
						continue
					}
					if n := identN - runeStarts[i]; n >= minTokenLen && n <= maxTokenLen {
						ok = yield(string(ident[starts[i]:]))
					}
				}
			}
			ident, starts, runeStarts, identN, joiner = ident[:0], starts[:0], runeStarts[:0], 0, 0
			return ok
		}
		for _, r := range text {
			switch {
			case unicode.IsLetter(r) || unicode.IsDigit(r):
				if wordN == 0 {
					if joiner != 0 {
						if identN++; identN <= maxIdentRunes {
							ident = utf8.AppendRune(ident, joiner)
						}
						joiner = 0
					}
					if identN < maxIdentRunes {
						starts, runeStarts = append(starts, len(ident)), append(runeStarts, identN)
					}
				}
				r = foldRune(r)
				if wordN++; wordN <= maxTokenLen {
					word = utf8.AppendRune(word, r)
				}
				if identN++; identN <= maxIdentRunes {
					ident = utf8.AppendRune(ident, r)
				}
			case wordN > 0 && isJoiner(r):
				if !flushWord() {
					return
				}
				joiner = r
			default:
				if !flushWord() || !flushIdent() {
					return
				}
			}
		}
		if flushWord() {
			flushIdent()
		}
	}
}

// Tokenize returns the distinct tokens of text worth indexing.
func Tokenize(text string) map[string]struct{} {
	out := make(map[string]struct{})
	for tok := range tokens(text) {
		if len(out) >= maxTokensPerDoc {
			break
		}
		out[tok] = struct{}{}
	}
	return out
}

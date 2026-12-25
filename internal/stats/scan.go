// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
	_ "modernc.org/sqlite"
)

// Record is one priced usage unit (one API response for Claude and Codex,
// one message for OpenCode).
type Record struct {
	Client     string    `json:"client"`
	Model      string    `json:"model"`
	Time       time.Time `json:"time"`
	Input      int64     `json:"in"`
	Output     int64     `json:"out"`
	CacheRead  int64     `json:"cr"`
	CacheWrite int64     `json:"cw"`
	Cost       float64   `json:"cost"`
	DedupKey   string    `json:"key,omitempty"` // requestId — cross-file dedup (subagent cache double-count)
	// Session is the "cli/id" key this usage belongs to, so a cost can be
	// shown against the session that incurred it. Derived from the file's
	// path rather than its contents: every scanner reads per-session files,
	// and the parsers should not each have to learn about session keys.
	Session  string `json:"sess,omitempty"`
	Messages int    `json:"msgs,omitempty"`
	// CacheWrite1h is the part of CacheWrite written with a 1-hour TTL.
	CacheWrite1h int64 `json:"cw1h,omitempty"`
	// VendorCost marks a Cost the CLI reported itself; every other record is
	// priced at read time so a pricing refresh reaches cached files too.
	VendorCost bool `json:"vc,omitempty"`
	// Estimated is set at read time with Cost: the price came from a family
	// fallback, not the table.
	Estimated bool `json:"-"`
}

// Prefilter needles — cheap byte scans that skip the JSON decode for the vast
// majority of transcript lines.
var (
	usageKey       = []byte(`"usage"`)
	tokenCountKey  = []byte("token_count")
	usageRecordKey = []byte("token_usage_record")
	turnContextKey = []byte("turn_context")
	sessionMetaKey = []byte("session_meta")
	assistantKey   = []byte(`"assistant"`)
)

// ScanUsage walks the local data of every data-bearing CLI and returns
// priced records, incrementally cached.
func ScanUsage(ctx context.Context) ([]Record, error) {
	cache := loadUsageCache()
	home, _ := config.UserHome()
	profiles, err := variant.Load()
	if err != nil {
		profiles = &variant.Store{}
	}

	type target struct {
		client string
		files  []string
		parse  func(path string) ([]Record, error)
		// key maps a usage file to the session it belongs to. Verified
		// against live data: the id each adapter reports is recoverable from
		// the path. A parser that knows better (a sub-agent's parent) sets
		// Session itself and the key is not applied.
		key func(path string) string
	}

	claudeHomes := []string{filepath.Join(home, ".claude")}
	if x := os.Getenv("CLAUDE_CONFIG_DIR"); x != "" && !slices.Contains(claudeHomes, x) {
		claudeHomes = append(claudeHomes, x)
	}
	for _, p := range profiles.ForCLI("claude") {
		if p.Home != "" && !slices.Contains(claudeHomes, p.Home) {
			claudeHomes = append(claudeHomes, p.Home)
		}
	}
	var claudeFiles, claudeCallFiles []string
	for _, h := range claudeHomes {
		_ = filepath.WalkDir(filepath.Join(h, "projects"), func(path string, d os.DirEntry, err error) error {
			switch {
			case err != nil || d.IsDir():
			case filepath.Ext(path) == ".jsonl":
				claudeFiles = append(claudeFiles, path)
			case strings.HasSuffix(path, ".jsonl.record") && filepath.Base(filepath.Dir(path)) == "model-calls":
				claudeCallFiles = append(claudeCallFiles, path)
			}
			return nil
		})
	}

	codexHomes := []string{filepath.Join(home, ".codex")}
	if x := os.Getenv("CODEX_HOME"); x != "" && !slices.Contains(codexHomes, x) {
		codexHomes = append(codexHomes, x)
	}
	for _, p := range profiles.ForCLI("codex") {
		if p.Home != "" && !slices.Contains(codexHomes, p.Home) {
			codexHomes = append(codexHomes, p.Home)
		}
	}
	var codexFiles []string
	for _, h := range codexHomes {
		matched, _ := adapter.GlobIn(h, "sessions", "*", "*", "*", "rollout-*.jsonl")
		codexFiles = append(codexFiles, matched...)
	}

	ocHomes := []string{filepath.Join(home, ".local", "share", "opencode")}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" && !slices.Contains(ocHomes, filepath.Join(x, "opencode")) {
		ocHomes = append(ocHomes, filepath.Join(x, "opencode"))
	}
	for _, p := range profiles.ForCLI("opencode") {
		if dir := filepath.Join(p.Home, "opencode"); p.Home != "" && !slices.Contains(ocHomes, dir) {
			ocHomes = append(ocHomes, dir)
		}
	}
	var ocDBFiles []string
	var ocLegacyFiles []string
	for _, h := range ocHomes {
		dbPath := filepath.Join(h, "opencode.db")
		if _, err := os.Stat(dbPath); err == nil {
			ocDBFiles = append(ocDBFiles, dbPath)
		}
		matched, _ := adapter.GlobIn(h, "storage", "message", "*", "*.json")
		ocLegacyFiles = append(ocLegacyFiles, matched...)
	}

	agyHomes := []string{filepath.Join(home, ".gemini", "antigravity-cli")}
	for _, p := range profiles.ForCLI("antigravity") {
		if dir := filepath.Join(p.Home, ".gemini", "antigravity-cli"); p.Home != "" && !slices.Contains(agyHomes, dir) {
			agyHomes = append(agyHomes, dir)
		}
	}

	// projects/<project>/<session-id>.jsonl, or a file under
	// projects/<project>/<session-id>/subagents/ (sub-agents, compaction
	// calls) whose cost belongs to the parent — sub-agents are never sessions.
	claudeKey := func(p string) string {
		for dir := filepath.Dir(p); filepath.Base(dir) != "projects" && filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
			if filepath.Base(dir) == "subagents" {
				return "claude/" + filepath.Base(filepath.Dir(dir))
			}
		}
		return "claude/" + strings.TrimSuffix(filepath.Base(p), ".jsonl")
	}
	targets := []target{
		{"claude", claudeFiles, parseClaudeUsage, claudeKey},
		// <session-id>/subagents/model-calls/*.jsonl.record (Claude Code 2.1.347+).
		{"claude", claudeCallFiles, parseClaudeModelCalls, claudeKey},
		{"codex", codexFiles, parseCodexUsage, func(p string) string {
			if id := codexRolloutID(p); id != "" {
				return "codex/" + id
			}
			return ""
		}},
		// opencode.db SQLite shared session database; Session is set per row.
		{"opencode", ocDBFiles, parseOpenCodeDatabaseUsage, func(string) string { return "" }},
		// storage/message/<session-id>/<message-id>.json (legacy)
		{"opencode", ocLegacyFiles, parseOpenCodeUsage, func(p string) string {
			return "opencode/" + filepath.Base(filepath.Dir(p))
		}},
	}

	agy := map[string]agyIndex{}
	maps.Copy(agy, cache.Agy)
	agyChanged := false
	for _, h := range agyHomes {
		files, _ := adapter.GlobIn(h, "conversations", "*.db")
		if len(files) == 0 {
			continue
		}
		idx, changed, idxErr := readAgyIndex(ctx, h, agy[h])
		agy[h], agyChanged = idx, agyChanged || changed
		targets = append(targets, target{"antigravity", files, func(p string) ([]Record, error) {
			records, err := parseAntigravityUsage(p, idx.Created[agyConversation(p)])
			// A creation time from an index that could not be read is not cached.
			return records, cmp.Or(err, idxErr)
		}, func(string) string { return "" }})
	}

	fresh := &usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{}, Agy: agy, loaded: cache.loaded}
	// The cache holds every priced record — several MB. Only rewrite it when
	// a file actually changed, so a warm `swrm stats` does no writes at all.
	dirty := false
	partial := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, tg := range targets {
		for _, f := range tg.files {
			if ctx.Err() != nil {
				wg.Wait()
				// Keep finished parses so a timed-out cold scan still warms the cache.
				if dirty {
					persisted := &usageCache{Version: usageCacheVersion, Files: make(map[string]usageCacheFile, len(cache.Files)+len(fresh.Files)), Agy: agy, loaded: cache.loaded}
					maps.Copy(persisted.Files, cache.Files)
					for f, entry := range fresh.Files {
						if !partial[f] {
							persisted.Files[f] = entry
						}
					}
					_ = mergeSaveUsageCache(persisted)
				}
				return nil, ctx.Err()
			}
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			// DBFingerprint adds the -wal file when one sits beside f, which
			// only SQLite databases have: new rows land there first.
			fp := adapter.DBFingerprint(f, st)
			if cached, ok := cache.Files[f]; ok && cached.Fingerprint == fp && !cached.Gone {
				mu.Lock()
				fresh.Files[f] = cached
				mu.Unlock()
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(f, fp string, parse func(string) ([]Record, error), key func(string) string) {
				defer wg.Done()
				defer func() { <-sem }()
				records, err := parseSafely(parse, f)
				if err == nil && isOpenCodeDB(f) {
					records = withDeleted(records, cache.Files[f].Records)
				}
				if sess := key(f); sess != "" {
					for i := range records {
						if records[i].Session == "" {
							records[i].Session = sess
						}
					}
				}
				mu.Lock()
				fresh.Files[f] = usageCacheFile{Fingerprint: fp, Records: records}
				if err != nil {
					// Report what was read, but never persist it: a cached
					// partial result would be trusted until the file changes.
					partial[f] = true
				}
				dirty = true
				mu.Unlock()
			}(f, fp, tg.parse, tg.key)
		}
	}
	wg.Wait()
	for p, cf := range cache.Files {
		if _, ok := fresh.Files[p]; ok || len(cf.Records) == 0 {
			continue
		}
		if !cf.Gone {
			cf.Gone = true
			dirty = true
		}
		fresh.Files[p] = cf
	}
	// Also dirty when entries were dropped (empty ones) — same count means
	// same set, since every other path was carried or matched above.
	if dirty || agyChanged || cache.legacy || len(fresh.Files) != len(cache.Files) {
		persisted := fresh
		if len(partial) > 0 {
			persisted = &usageCache{Version: usageCacheVersion, Files: make(map[string]usageCacheFile, len(fresh.Files)), Agy: agy, loaded: cache.loaded}
			for f, entry := range fresh.Files {
				if !partial[f] {
					persisted.Files[f] = entry
				} else if old, ok := cache.Files[f]; ok {
					persisted.Files[f] = old
				}
			}
		}
		if mergeSaveUsageCache(persisted) == nil && cache.legacy {
			_ = os.Rename(legacyUsageCachePath(), legacyUsageCachePath()+".migrated")
		}
	}

	seen := map[string]bool{}
	pc := pricer{}
	var out []Record
	for _, p := range originalsFirst(fresh.Files) {
		parents := agy[filepath.Dir(filepath.Dir(p))].Parents
		for _, r := range fresh.Files[p].Records {
			if r.DedupKey != "" {
				if seen[r.DedupKey] {
					continue
				}
				seen[r.DedupKey] = true
			}
			if r.Client == "antigravity" {
				r.Session = "antigravity/" + rootSession(parents, strings.TrimPrefix(r.Session, "antigravity/"))
			}
			r.Cost, r.Estimated = pc.priceEstimate(r)
			out = append(out, r)
		}
	}
	return out, nil
}

// parseSafely is parse(f) with a panic made f's error: bubbletea recovers only
// its own goroutines, so a panic here would leave the terminal in the alt screen.
func parseSafely(parse func(string) ([]Record, error), f string) (records []Record, err error) {
	defer func() {
		if p := recover(); p != nil {
			records, err = nil, fmt.Errorf("parse %s: %v", f, p)
		}
	}()
	return parse(f)
}

// originalsFirst orders files so that a response several of them hold is
// billed to the session that made it, not to a fork's copy.
func originalsFirst(files map[string]usageCacheFile) []string {
	type file struct {
		path    string
		rank    int
		records []Record
	}
	list := make([]file, 0, len(files))
	for p, cf := range files {
		if len(cf.Records) > 0 {
			list = append(list, file{p, copyRank(p), cf.Records})
		}
	}
	slices.SortFunc(list, func(a, b file) int {
		if c := cmp.Or(cmp.Compare(a.rank, b.rank), a.records[0].Time.Compare(b.records[0].Time)); c != 0 {
			return c
		}
		// A fork copies its original's times and moves on at once; the original
		// does later or never, and once it does its mtime is the newer one.
		return cmp.Or(ownStart(b.records, a.records).Compare(ownStart(a.records, b.records)),
			cmp.Compare(mtime(a.path), mtime(b.path)), strings.Compare(a.path, b.path))
	})
	paths := make([]string, len(list))
	for i, f := range list {
		paths[i] = f.path
	}
	return paths
}

// mtime is 0 for a file that is gone, which makes it the oldest.
func mtime(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixNano()
}

// copyRank puts files that only repeat another's responses last: sub-agent
// transcripts, and the message files OpenCode migrated into its database.
func copyRank(path string) int {
	if strings.Contains(path, "/subagents/") || strings.Contains(path, "/storage/message/") {
		return 1
	}
	return 0
}

// farFuture stands for a session that never moved on from its copied part.
var farFuture = time.Unix(1<<40, 0)

// ownStart is when records first holds a response other lacks.
func ownStart(records, other []Record) time.Time {
	have := make(map[string]bool, len(other))
	for _, r := range other {
		have[r.DedupKey] = true
	}
	for _, r := range records {
		if !have[r.DedupKey] {
			return r.Time
		}
	}
	return farFuture
}

// withDeleted adds to a fresh read of a database the cached records whose
// message is gone from it: deleting a session does not refund it.
func withDeleted(read, cached []Record) []Record {
	have := make(map[string]bool, len(read))
	for _, r := range read {
		have[r.DedupKey] = true
	}
	for _, r := range cached {
		if r.DedupKey != "" && !have[r.DedupKey] {
			have[r.DedupKey] = true
			read = append(read, r)
		}
	}
	return read
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"bufio"
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	_ "modernc.org/sqlite"
)

// usageCache persists per-file scan results keyed by fingerprint, so a
// rescan only parses changed files.
type usageCache struct {
	Version int                       `json:"version"`
	Files   map[string]usageCacheFile `json:"files"`
	// Agy is each agy home's summaries index, keyed by the home.
	Agy map[string]agyIndex `json:"-"`

	legacy bool   // read from legacyUsageCachePath; save, then retire it
	keep   bool   // the file on disk is newer than this build, or unreadable: never overwrite it
	loaded string // usage.gob's fingerprint when this cache was decoded from it
}

type usageCacheFile struct {
	Fingerprint string   `json:"fp"`
	Records     []Record `json:"records"`
	// Gone marks a file no longer scanned — usually one the vendor deleted
	// (Claude's cleanupPeriodDays). Its records are the only copy of that
	// spend, so they are kept rather than derived.
	Gone bool `json:"gone,omitempty"`
}

// agyIndex is what an agy home's conversation_summaries.db says, kept under
// its fingerprint so a warm scan opens no database. A parent is never dropped:
// a deleted sub-agent's spend still belongs to its root.
type agyIndex struct {
	Fingerprint string
	Parents     map[string]string
	Created     map[string]time.Time
}

// usageCacheVersion invalidates the cache when the Record shape or the
// parsing rules change. Entries whose file still exists are rescanned;
// entries whose file is gone cannot be, so they are carried across.
const usageCacheVersion = 13

// usageCacheMinMigratable is the oldest version whose Record JSON the
// current shape still reads.
const usageCacheMinMigratable = 4

// The cache is gob: it decodes far faster than JSON, and it is decoded on
// every TUI start and before every guarded launch.
func usageCachePath() string { return filepath.Join(config.CacheDir(), "usage.gob") }

// legacyUsageCachePath is the JSON cache older builds wrote. It is read once,
// when no gob exists, and renamed *.migrated after the first save — it holds
// the only record of spend in deleted transcripts.
func legacyUsageCachePath() string { return filepath.Join(config.CacheDir(), "usage.json") }

func loadUsageCache() *usageCache {
	empty := &usageCache{Version: usageCacheVersion, Files: map[string]usageCacheFile{}}
	var c usageCache
	loaded := ""
	if f, err := os.Open(usageCachePath()); err == nil {
		if st, err := f.Stat(); err == nil {
			loaded = adapter.FileFingerprint(st)
		}
		err := gob.NewDecoder(bufio.NewReader(f)).Decode(&c)
		_ = f.Close()
		if err != nil || c.Files == nil {
			// Its Gone entries are the only record of pruned transcripts'
			// spend: keep the file aside rather than save over it.
			_ = os.Rename(usageCachePath(), usageCachePath()+".corrupt-"+time.Now().Format("20060102T150405.000000000"))
			return empty
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		empty.keep = true
		return empty
	} else {
		data, err := os.ReadFile(legacyUsageCachePath())
		if err != nil {
			return empty
		}
		if json.Unmarshal(data, &c) != nil || c.Files == nil {
			return empty
		}
		c.legacy = true
		empty.legacy = true
	}
	if c.Version == usageCacheVersion {
		c.loaded = loaded
		return &c
	}
	if c.Version > usageCacheVersion {
		empty.keep = true
		return empty
	}
	if c.Version < usageCacheMinMigratable {
		return empty
	}
	// Older parse rules: rescan what still exists, keep what cannot be.
	for p, cf := range c.Files {
		_, err := os.Stat(p)
		if err == nil && isOpenCodeDB(p) {
			empty.Files[p] = usageCacheFile{Records: cf.Records} // withDeleted keeps the ids the rescan misses
		}
		if err == nil || len(cf.Records) == 0 {
			continue
		}
		for i := range cf.Records {
			// Before v5 every Cost was stored; only OpenCode's could be its own.
			cf.Records[i].VendorCost = cf.Records[i].Client == "opencode" && cf.Records[i].Cost > 0
		}
		cf.Gone = true
		empty.Files[p] = cf
	}
	return empty
}

// mergeSaveUsageCache saves under a cross-process lock, first carrying across
// any Gone entry or deleted OpenCode message another process wrote since this
// scan loaded the cache.
func mergeSaveUsageCache(c *usageCache) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := filelock.Acquire(ctx, usageCachePath()+".lock")
	if err != nil {
		return err
	}
	defer unlock()
	// Unchanged since c was decoded from it: c already carries all it holds.
	if st, err := os.Stat(usageCachePath()); err == nil && c.loaded != "" && adapter.FileFingerprint(st) == c.loaded {
		return saveUsageCache(c)
	}
	disk := loadUsageCache()
	if disk.keep {
		return nil
	}
	for h, idx := range disk.Agy {
		if _, ok := c.Agy[h]; !ok {
			if c.Agy == nil {
				c.Agy = map[string]agyIndex{}
			}
			c.Agy[h] = idx
		}
	}
	for p, cf := range disk.Files {
		mine, ok := c.Files[p]
		if !ok && cf.Gone && len(cf.Records) > 0 {
			c.Files[p] = cf
		}
		if ok && isOpenCodeDB(p) {
			mine.Records = withDeleted(mine.Records, cf.Records)
			c.Files[p] = mine
		}
	}
	return saveUsageCache(c)
}

func saveUsageCache(c *usageCache) error {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	if err := os.MkdirAll(config.CacheDir(), 0o755); err != nil {
		return err
	}
	return config.WriteFileAtomic(usageCachePath(), buf.Bytes(), 0o600)
}

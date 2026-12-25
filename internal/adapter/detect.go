// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/config"
)

// detectCacheVersion invalidates every entry when the cache shape changes.
const detectCacheVersion = 1

// detectTTL is a backstop, not the primary invalidator: the binary
// fingerprint already catches upgrades. This only bounds how long a stale
// entry can survive some path we didn't anticipate.
const detectTTL = 7 * 24 * time.Hour

type detectCache struct {
	Version int                    `json:"version"`
	Entries map[string]detectEntry `json:"entries"`
}

type detectEntry struct {
	// Fingerprint is the binary's mtime+size at detection time. A CLI's
	// version can't change without its binary changing, so a match means the
	// cached Detection is still true and we can skip the subprocess.
	Fingerprint string    `json:"fp"`
	CheckedAt   time.Time `json:"checkedAt"`
	Detection   Detection `json:"detection"`
}

func detectCachePath() string { return filepath.Join(config.CacheDir(), "detect.json") }

// VersionOutput runs `bin --version` and returns its stdout. WaitDelay stops
// a child left holding the pipe (a CLI starting a background server) from
// keeping Output waiting after the CLI itself exits or ctx ends.
func VersionOutput(ctx context.Context, bin string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // exited 0; only the pipe was still held open
	}
	return out, err
}

// DetectAll runs every adapter's Detect concurrently, reusing cached results
// for binaries that haven't changed.
//
// Each Detect shells out to `<cli> --version`, so the adapters are checked concurrently.
func DetectAll(ctx context.Context, adapters []Adapter) map[string]Detection {
	cache := loadDetectCache()
	fresh := make(map[string]detectEntry, len(adapters))
	out := make(map[string]Detection, len(adapters))

	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, a := range adapters {
		id := a.Info().ID
		if e, ok := cache.Entries[id]; ok && detectEntryValid(e) {
			// Goroutines from earlier iterations write these maps too.
			mu.Lock()
			out[id] = e.Detection
			fresh[id] = e
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(a Adapter, id string) {
			defer wg.Done()
			defer func() { _ = recover() }() // a probe bug is no detection, never cached
			det, err := a.Detect(ctx)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			out[id] = det
			if e, ok := newDetectEntry(det); ok {
				fresh[id] = e
			}
		}(a, id)
	}
	wg.Wait()

	if !maps.Equal(fresh, cache.Entries) {
		saveDetectCache(&detectCache{Version: detectCacheVersion, Entries: fresh})
	}
	return out
}

// Installed pairs an adapter with the detection that found it.
type Installed struct {
	Adapter   Adapter
	Detection Detection
}

// InstalledAll returns every registered adapter whose CLI is actually
// present, in registry order — the shape almost every caller wants.
func InstalledAll(ctx context.Context) []Installed {
	all := All()
	dets := DetectAll(ctx, all)
	out := make([]Installed, 0, len(all))
	for _, a := range all {
		if det, ok := dets[a.Info().ID]; ok && det.Installed {
			out = append(out, Installed{Adapter: a, Detection: det})
		}
	}
	return out
}

// detectEntryValid reports whether a cached entry still describes the binary
// on disk.
func detectEntryValid(e detectEntry) bool {
	if os.Getenv("SWRM_NO_DETECT_CACHE") != "" {
		return false
	}
	if e.Fingerprint == "" || e.Detection.Version == "" || time.Since(e.CheckedAt) > detectTTL {
		return false
	}
	st, err := os.Stat(e.Detection.BinaryPath)
	if err != nil {
		return false
	}
	return FileFingerprint(st) == e.Fingerprint
}

// newDetectEntry builds a cacheable entry, or reports false when there is no
// stable binary to fingerprint (CLI not installed — that path is already
// fast, since Detect never spawns anything) or its version check failed.
func newDetectEntry(det Detection) (detectEntry, bool) {
	if !det.Installed || det.BinaryPath == "" || det.Version == "" {
		return detectEntry{}, false
	}
	st, err := os.Stat(det.BinaryPath)
	if err != nil {
		return detectEntry{}, false
	}
	return detectEntry{
		Fingerprint: FileFingerprint(st),
		CheckedAt:   time.Now(),
		Detection:   det,
	}, true
}

func loadDetectCache() *detectCache {
	c := &detectCache{Version: detectCacheVersion, Entries: map[string]detectEntry{}}
	data, err := os.ReadFile(detectCachePath())
	if err != nil {
		return c
	}
	var got detectCache
	if json.Unmarshal(data, &got) != nil || got.Version != detectCacheVersion || got.Entries == nil {
		return c
	}
	return &got
}

func saveDetectCache(c *detectCache) {
	data, err := json.Marshal(c)
	if err != nil {
		return
	}
	if os.MkdirAll(config.CacheDir(), 0o755) != nil {
		return
	}
	_ = config.WriteFileAtomic(detectCachePath(), data, 0o644)
}

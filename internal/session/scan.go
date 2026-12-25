// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"

	"github.com/maxpill/swrm/internal/adapter"
)

// ScanResult carries one adapter's fresh session list (or its error), and
// the source states its scan leaves for the next one.
type ScanResult struct {
	CLIID    string
	Sessions []adapter.Session
	Sources  map[string]adapter.SourceState
	Err      error
}

// Mergeable reports whether Sessions is a whole picture of the CLI. Merge
// replaces everything cached for it, so a failed or cancelled scan must not
// be merged; a PartialError already carries the failed homes' known entries.
func (r ScanResult) Mergeable() bool {
	var partial *adapter.PartialError
	return r.CLIID != "" && (r.Err == nil || errors.As(r.Err, &partial))
}

// MergeScan drains results into cache and returns every adapter error,
// prefixed with its CLI, so no caller can silently drop one.
func MergeScan(cache *Cache, results <-chan ScanResult) []error {
	var errs []error
	for r := range results {
		cache.MergeResult(r)
		if r.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.CLIID, r.Err))
		}
	}
	return errs
}

// ScanAll lists sessions from every adapter concurrently. Adapters that
// don't support local enumeration are skipped. Results stream on the
// returned channel, which closes when all scans finish.
//
// known carries the previous scan's sessions indexed by source path (see
// Cache.KnownByPath) so adapters can skip files that haven't changed; pass
// nil to force a full rescan.
func ScanAll(ctx context.Context, adapters []adapter.Adapter, known map[string]adapter.Session) <-chan ScanResult {
	return scanAll(ctx, adapters, known, nil)
}

// Scan is ScanAll over what c knows: unchanged files are reused and grown
// ones resumed. It reads c before returning, so call it where c is owned.
func (c *Cache) Scan(ctx context.Context, adapters []adapter.Adapter) <-chan ScanResult {
	return scanAll(ctx, adapters, c.KnownByPath(), maps.Clone(c.Sources))
}

// scanAll gives each adapter its own CLI's states from prev, and returns the
// states its scan leaves.
func scanAll(ctx context.Context, adapters []adapter.Adapter, known map[string]adapter.Session, prev map[string]adapter.SourceState) <-chan ScanResult {
	out := make(chan ScanResult, len(adapters))
	var wg sync.WaitGroup
	for _, a := range adapters {
		if !a.Capabilities().LocalSessionEnumeration {
			continue
		}
		wg.Add(1)
		id := a.Info().ID
		mine := maps.Clone(prev)
		maps.DeleteFunc(mine, func(_ string, st adapter.SourceState) bool { return st.CLI != id })
		go func(a adapter.Adapter) {
			defer wg.Done()
			r := ScanResult{CLIID: id}
			defer func() {
				// A parser bug is this adapter's error, never a dead terminal.
				if p := recover(); p != nil {
					r.Sessions, r.Sources, r.Err = nil, nil, fmt.Errorf("panic: %v", p)
				}
				out <- r
			}()
			sources := adapter.NewSources(mine)
			r.Sessions, r.Err = a.ListSessions(ctx, adapter.ListOpts{Known: known, Sources: sources})
			r.Sources = sources.States()
			for p, st := range r.Sources {
				st.CLI = id
				r.Sources[p] = st
			}
		}(a)
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out
}

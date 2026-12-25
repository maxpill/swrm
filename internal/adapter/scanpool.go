// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// scanWorkers bounds concurrent file parsing. Session scanning is IO-bound
// with a JSON-decode tail, so a small multiple of the core count would just
// thrash the page cache; 8 is plenty to saturate an SSD.
func scanWorkers() int {
	return min(runtime.NumCPU(), 8)
}

// ScanFiles turns a list of session files into Sessions, in parallel, parsing
// only the files that changed.
//
// A file whose fingerprint still matches its entry in known is reused
// verbatim — that is the difference between re-reading every transcript on
// every launch and doing almost no work at all. parse runs on a worker
// goroutine and must not touch shared state; it returns false to drop a file
// (unparseable, or not a real session).
//
// A cancelled ctx returns its error and no sessions: callers replace a CLI's
// whole cached set with the result, so a partial list would erase history.
func ScanFiles(
	ctx context.Context,
	files []string,
	known map[string]Session,
	parse func(path string, st os.FileInfo, fingerprint string) (Session, bool),
) ([]Session, error) {
	out := make([]Session, len(files))
	filled := make([]bool, len(files))

	var wg sync.WaitGroup
	sem := make(chan struct{}, scanWorkers())
	for i, f := range files {
		if ctx.Err() != nil {
			break
		}
		st, err := os.Stat(f)
		if err != nil {
			continue
		}
		fp := FileFingerprint(st)
		if cached, ok := known[f]; ok && cached.Fingerprint == fp {
			out[i], filled[i] = cached, true
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, f string, st os.FileInfo, fp string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				// A parser bug must not kill swrm: keep what was known, unfingerprinted so it is retried.
				if recover() != nil {
					cached, ok := known[f]
					cached.Fingerprint = ""
					out[i], filled[i] = cached, ok
				}
			}()
			if ctx.Err() != nil {
				return
			}
			if s, ok := parse(f, st, fp); ok {
				out[i], filled[i] = s, true
			}
		}(i, f, st, fp)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Compact in place — write index never overtakes read index.
	res := out[:0]
	for i := range out {
		if filled[i] {
			res = append(res, out[i])
		}
	}
	return res, nil
}

// FinishList applies the shared tail of every ListSessions implementation:
// newest first, then Limit. Stable so equal timestamps keep a deterministic
// order (golden tests depend on it).
func FinishList(sessions []Session, opts ListOpts) []Session {
	slices.SortStableFunc(sessions, func(a, b Session) int {
		if cmp := b.LastActiveAt.Compare(a.LastActiveAt); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.CLI, b.CLI); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	if opts.Limit > 0 && len(sessions) > opts.Limit {
		sessions = sessions[:opts.Limit]
	}
	return sessions
}

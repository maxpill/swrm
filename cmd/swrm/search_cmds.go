// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

// runSearch handles `swrm search <query>` and `swrm search --reindex`.
func runSearch(args []string) error {
	opts, err := parseSearchArgs(args)
	if err != nil {
		return err
	}
	query, reindex := opts.Query, opts.Reindex

	q, err := search.ParseQuery(query)
	if err != nil {
		return err
	}

	idx, err := ensureIndex(reindex)
	if err != nil {
		return err
	}
	if query == "" {
		return nil
	}

	results, total := idx.SearchQueryTotal(q, opts.Limit)
	if len(results) == 0 {
		if opts.JSON {
			fmt.Println("[]")
			return nil
		}
		fmt.Printf("no sessions matching %s\n", q.Describe())
		return nil
	}
	// Snippets read transcripts, so they are only fetched for what will be
	// printed.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results = search.Snippets(ctx, results, q, len(results))

	if opts.JSON {
		return json.NewEncoder(os.Stdout).Encode(results)
	}
	for _, r := range results {
		branch := adapter.StripControls(r.Doc.Branch)
		if branch != "" {
			branch = "⎇ " + branch
		}
		fmt.Printf("%s\t%s\t%s\t%s\n", r.Doc.Key(), branch, adapter.StripControls(r.Doc.Cwd), adapter.StripControls(r.Doc.Title))
		if r.Snippet != "" {
			fmt.Printf("    %s\n", r.Snippet)
		}
	}
	fmt.Fprintf(os.Stderr, "\n%d sessions matched %s\n", total, q.Describe())
	return nil
}

// ensureIndex brings the index up to date with a fresh session scan before every search. Both steps are
// fingerprint-incremental, so an unchanged machine pays for stats, not transcripts.
func ensureIndex(force bool) (*search.Index, error) {
	cache, err := loadCacheForWrite(config.SessionCachePath())
	if err != nil {
		return nil, err
	}
	// --reindex has to rescan, not reuse the cache. Update carries a doc across
	// untouched when its fingerprint is unchanged, so a session whose transcript
	// was moved or deleted stays in the index for as long as the cache still
	// lists it — reindexing against a stale list can never evict it.
	ctx := context.Background()
	scan := cache.Scan
	if force {
		scan = func(ctx context.Context, as []adapter.Adapter) <-chan session.ScanResult {
			return session.ScanAll(ctx, as, nil)
		}
	}
	before, _ := json.Marshal(cache.Sessions)
	warnScan(session.MergeScan(cache, scan(ctx, adapter.All())))
	// Compared as the bytes Save would write: equal instants decoded from the
	// cache and read by an adapter differ in time.Location, so DeepEqual lies.
	if after, _ := json.Marshal(cache.Sessions); !bytes.Equal(before, after) {
		_ = cache.Save(config.SessionCachePath())
	}
	sessions := cache.Sessions

	start := time.Now()
	idx, stats, err := search.Update(ctx, sessions)
	if err != nil {
		return nil, err
	}
	if !force && stats.Indexed == 0 {
		return idx, nil
	}
	fmt.Fprintf(os.Stderr, "indexed %d, reused %d, %d tokens across %d sessions in %s\n",
		stats.Indexed, stats.Skipped, stats.Tokens, stats.Docs, time.Since(start).Round(time.Millisecond))
	if stats.Failures > 0 {
		fmt.Fprintf(os.Stderr, "%d transcripts unreadable\n", stats.Failures)
	}
	return idx, nil
}

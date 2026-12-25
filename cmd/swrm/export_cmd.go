// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/export"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/stats"
)

const exportUsage = "swrm export <cli>/<id> [-o path] [-f]"

// runExport handles `swrm export <cli>/<id> [-o path] [-f]`. "-o -" writes to
// stdout; the default writes <cli>-<title-slug>-<short-id>.md into the current
// directory and prints the path. An existing file is never overwritten
// without -f/--force.
func runExport(args []string) error {
	target, out := "", ""
	force := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-f" || args[i] == "--force":
			force = true
		case args[i] == "-o" && i+1 < len(args):
			i++
			out = args[i]
		case strings.HasPrefix(args[i], "-"):
			return fmt.Errorf("unknown flag %q — usage: %s", args[i], exportUsage)
		case target == "":
			target = args[i]
		default:
			return fmt.Errorf("usage: %s", exportUsage)
		}
	}
	if target == "" || !strings.Contains(target, "/") {
		return fmt.Errorf("usage: %s — ids come from `swrm sessions`", exportUsage)
	}

	ctx := context.Background()
	sess, err := findSession(ctx, target)
	if err != nil {
		return err
	}
	a, ok := adapter.ByID(sess.CLI)
	if !ok {
		return fmt.Errorf("no adapter for %q", sess.CLI)
	}
	msgs, err := a.Messages(ctx, *sess)
	if err != nil {
		return fmt.Errorf("%s sessions cannot be exported: %w", sess.CLI, err)
	}

	cost := 0.0
	if costs, err := stats.CostBySession(ctx); err == nil {
		cost = costs[session.Key(*sess)]
	}
	doc := export.Markdown(*sess, msgs, cost)

	if out == "-" {
		fmt.Print(doc)
		return nil
	}
	if out == "" {
		out = export.Filename(*sess)
	}
	if err := writeBundleFile(out, []byte(doc), force); err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

// findSession resolves "cli/id" against the session cache, rescanning once
// when the cache doesn't know it yet.
func findSession(ctx context.Context, key string) (*adapter.Session, error) {
	cache, _ := session.Load(config.SessionCachePath())
	if s := cache.ByKey(key); s != nil {
		return s, nil
	}
	warnScan(session.MergeScan(cache, cache.Scan(ctx, adapter.All())))
	if s := cache.ByKey(key); s != nil {
		return s, nil
	}
	return nil, fmt.Errorf("no session %q — ids come from `swrm sessions`", key)
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/maxpill/swrm/internal/pricing"
	"github.com/maxpill/swrm/internal/stats"
)

// runStats prints the cross-CLI usage report (computed from each CLI's own
// local data; pricing from the LiteLLM community table).
func runStats(args []string) error {
	opts, err := parseStatsArgs(args)
	if err != nil {
		return err
	}
	rng := opts.Range
	if opts.RefreshPrices && !pricing.RefreshNow() {
		fmt.Fprintln(os.Stderr, "swrm: the pricing table could not be downloaded; costs use the prices swrm already had")
	}
	report, fresh := stats.Cached(rng)
	if !fresh || opts.RefreshPrices {
		var err error
		report, err = stats.Fetch(context.Background(), rng)
		if err != nil {
			return err
		}
	}

	if opts.JSON {
		return json.NewEncoder(os.Stdout).Encode(report)
	}

	label := rng
	if label == "" {
		label = "all time"
	}
	fmt.Printf("usage (%s) — local data, LiteLLM pricing\n\n", label)
	byClient := report.ByClient()
	clients := make([]string, 0, len(byClient))
	for c := range byClient {
		clients = append(clients, c)
	}
	sort.Slice(clients, func(i, j int) bool { return byClient[clients[i]].Cost > byClient[clients[j]].Cost })

	var total float64
	estimated := false
	for _, c := range clients {
		e := byClient[c]
		total += e.Cost
		estimated = estimated || e.Estimated
		fmt.Printf("%-12s %s   %6.1fM in / %6.1fM out / %7.1fM cache   %d msgs\n",
			c, money(e.Cost, e.Estimated), float64(e.Input)/1e6, float64(e.Output)/1e6,
			float64(e.CacheRead+e.CacheWrite)/1e6, e.MessageCount)
	}
	fmt.Printf("\n%-12s %s\n", "total", money(total, estimated))

	fmt.Println("\nby model (top 10):")
	entries := append([]stats.Entry(nil), report.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Cost > entries[j].Cost })
	for i, e := range entries {
		if i >= 10 {
			break
		}
		fmt.Printf("  %s  %-10s %s\n", money(e.Cost, e.Estimated), e.Client, e.Model)
	}
	if estimated {
		fmt.Println("\n~ estimate: the price table has no entry for a model here, so a family rate was used")
	}
	return nil
}

// money right-aligns an amount to the width of "$%9.2f", prefixing "~" when it is an estimate.
func money(v float64, estimated bool) string {
	if estimated {
		return fmt.Sprintf("~$%8.2f", v)
	}
	return fmt.Sprintf("$%9.2f", v)
}

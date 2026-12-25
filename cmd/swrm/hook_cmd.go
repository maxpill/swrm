// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/hookruntime"
)

// runHook implements `swrm hook exec --cli <id> [--policy <path>]`: the single
// runtime behind every generated hook entry. The actual evaluation lives in
// internal/hookruntime; this entry point parses argv and delegates. Bad usage
// exits 2 — Claude treats any other non-zero exit as "run the tool anyway".
func runHook(args []string) {
	cliID, policyPath := "", ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--cli" && i+1 < len(args):
			i++
			cliID = args[i]
		case args[i] == "--policy" && i+1 < len(args):
			i++
			policyPath = args[i]
		}
	}
	if len(args) == 0 || args[0] != "exec" || cliID == "" {
		fmt.Fprintln(os.Stderr, "usage: swrm hook exec --cli <id> [--policy <path>]")
		os.Exit(2)
	}
	hookruntime.Execute(context.Background(), hookRegistry(cliID), cliID, policyPath)
}

// hookRegistry holds cliID's adapter alone; an unknown id gets an empty one,
// which the runtime denies (exit 2).
func hookRegistry(cliID string) adapter.Registry {
	for _, c := range clis {
		if c.id == cliID {
			return adapter.MustNewRegistry(c.build())
		}
	}
	return adapter.Registry{}
}

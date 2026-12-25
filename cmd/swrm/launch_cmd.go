// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"cmp"
	"context"
	"fmt"
	"os"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/variant"
)

// passthrough replaces the swrm process with the target CLI — zero overhead
// once launched.
func passthrough(a adapter.Adapter, variantName string, args []string) {
	cliID := a.Info().ID
	launchArgs, err := parseLaunchArgs(args)
	if err != nil {
		fatal(err)
	}
	cwd, _ := os.Getwd()

	// Pick variant name: argument target > --variant > --preset
	chosenVariant := variantName
	flagVariant := cmp.Or(launchArgs.Variant, launchArgs.Preset)
	if chosenVariant != "" && flagVariant != "" && flagVariant != chosenVariant {
		fatal(fmt.Errorf("%s@%s and --variant %s name different profiles; pick one", cliID, chosenVariant, flagVariant))
	}
	if chosenVariant == "" {
		chosenVariant = flagVariant
	}

	vStore, err := variant.Load()
	if err != nil {
		fatal(err)
	}
	spec, err := a.LaunchCommand(cwd, launchArgs.Args)
	if err != nil {
		fatal(err)
	}
	syncBeforeLaunch()
	v, env, err := launch.Prepare(vStore, cliID, chosenVariant, cwd, launchArgs.Env, func(v *variant.Variant, explicit bool) *variant.Variant {
		picked, note := account.Failover(context.Background(), vStore, v, explicit)
		if note != "" {
			fmt.Fprintln(os.Stderr, "swrm:", note)
		}
		return picked
	})
	if err != nil {
		fatal(err)
	}
	runGuards(cliID, env)
	if v != nil && !v.IsStandard {
		fmt.Fprintf(os.Stderr, "swrm: %s@%s\n", cliID, v.Name)
	}
	if err := launch.ExecEnv(spec, env); err != nil {
		fatal(err)
	}
}

// runGuards prints warnings and exits on a block (overridable via env — the
// guard says how). env is the merged environment the CLI will launch with.
func runGuards(cliID string, env []string) {
	r := guard.CheckAll(context.Background(), cliID, env)
	switch r.Level {
	case guard.Warn:
		fmt.Fprintln(os.Stderr, r.Message)
	case guard.Block:
		fmt.Fprintln(os.Stderr, r.Message)
		os.Exit(1)
	}
}

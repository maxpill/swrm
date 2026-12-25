// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package guard runs pre-launch checks before a CLI is exec'd.
package guard

import (
	"context"
	"os"
	"strings"
)

type Level int

const (
	Allow Level = iota
	Warn
	Block
)

type Result struct {
	Level   Level
	Message string
}

// Guard checks whether launching the given CLI is advisable right now.
type Guard interface {
	// AppliesTo returns true when this guard covers the CLI.
	AppliesTo(cliID string) bool
	// Check judges the launch that env describes — the merged environment the
	// CLI will actually run with, so a guard reads the account it is about to
	// spend rather than the one the shell happens to hold.
	Check(ctx context.Context, env []string) Result
}

// Getenv looks key up in env, last entry winning as exec does. A nil env
// means the process environment.
func Getenv(env []string, key string) string {
	if env == nil {
		return os.Getenv(key)
	}
	val := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			val = v
		}
	}
	return val
}

var guards []Guard

// Register adds a guard that every launch runs.
func Register(g Guard) { guards = append(guards, g) }

// Reset drops every registered guard, for tests.
func Reset() { guards = nil }

// CheckAll runs every guard that applies to the CLI; the most severe result wins.
func CheckAll(ctx context.Context, cliID string, env []string) Result {
	worst := Result{Level: Allow}
	for _, g := range guards {
		if !g.AppliesTo(cliID) {
			continue
		}
		if r := g.Check(ctx, env); r.Level > worst.Level {
			worst = r
		}
	}
	return worst
}

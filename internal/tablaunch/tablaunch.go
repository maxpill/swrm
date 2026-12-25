// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package tablaunch opens a prepared CLI launch in a new terminal tab, after the
// guards agree to it.
package tablaunch

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/terminaltab"
	"github.com/maxpill/swrm/internal/variant"
)

// BlockedError is a launch a guard refused; nothing was opened.
type BlockedError struct{ Message string }

func (e BlockedError) Error() string { return e.Message }

// Open opens spec in a new tab after the guard check; profile names it in
// the manual command a failure prints.
func Open(cli, profile string, spec process.Spec, env []string) (string, error) {
	base := os.Environ()
	// env is the launch's whole environment; merging it over base would undo what it removed.
	finalEnv := env
	if finalEnv == nil {
		finalEnv = base
	}
	res := guard.CheckAll(context.Background(), cli, finalEnv)
	if res.Level == guard.Block {
		return "", BlockedError{Message: res.Message}
	}
	target := cli
	if profile != "" {
		target += "@" + profile
	}
	if err := terminaltab.OpenDetected(target, spec, envOverlay(base, finalEnv)); err != nil {
		return "", err
	}
	if res.Level == guard.Warn {
		return res.Message, nil
	}
	return "", nil
}

// homeVars travel even when swrm already holds them: the tab's shell starts from the terminal's env.
var homeVars = map[string]bool{
	"CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true,
	"HOME": true, "SWRM_HOME": true, config.UserHomeEnv: true,
}

// launchScoped are the names a launch sets or drops itself. The tab's shell
// may export one from an rc file swrm never read, so one env lacks is unset.
var launchScoped = []string{
	"CLAUDE_CODE_OAUTH_TOKEN", "CURSOR_API_KEY", variant.TokenEnvMarker, variant.EnvMarker,
	"CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", config.UserHomeEnv,
}

// envOverlay is what env sets beyond base, plus its home variables, then the
// bare names of base variables env drops and of launch-scoped ones it lacks.
// The new tab's shell starts from the user's own environment, so only the
// launch's differences need carrying.
func envOverlay(base, env []string) []string {
	have := make(map[string]string, len(base))
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			have[k] = v
		}
	}
	var out []string
	kept := make(map[string]bool, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		kept[k] = true
		if old, seen := have[k]; ok && (!seen || old != v || homeVars[k]) {
			out = append(out, kv)
		}
	}
	scoped := launchScoped
	if kept["CLAUDE_CONFIG_DIR"] || kept["CLAUDE_CODE_OAUTH_TOKEN"] {
		// Claude Code prefers either of these to an account's own login (see launch.Env).
		scoped = append(slices.Clone(scoped), launch.AccountDropped...)
	}
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && !kept[k] {
			out = append(out, k)
			kept[k] = true
		}
	}
	for _, k := range scoped {
		if !kept[k] {
			out = append(out, k)
			kept[k] = true
		}
	}
	return out
}

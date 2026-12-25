// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package launch replaces the swrm process with a target CLI.
package launch

import (
	"github.com/maxpill/swrm/internal/process"
)

// Exec is a thin alias for process.Exec, kept so call sites that already
// imported launch for this primitive do not need a second import.
func Exec(spec process.Spec) error {
	return process.Exec(spec)
}

// ExecEnv is a thin alias for process.ExecEnv.
func ExecEnv(spec process.Spec, env []string) error {
	return process.ExecEnv(spec, env)
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package process owns the generic side-effect boundary: process
// specification, environment overlay construction, and process replacement.
//
// process does not depend on adapter, account, launch or any vendor
// package. Anything that needs to spawn a subprocess passes a Spec; any
// code that needs to layer environment variables passes slices through
// MergeEnv.
package process

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Spec is a fully-resolved command ready to exec: argv[0] must be an
// absolute binary path or a name resolvable via $PATH.
type Spec struct {
	Cmd  string
	Args []string
	Dir  string
}

// ShortArg is an argument for display: one over 80 runes (a whole
// conversation passed as a prompt) is cut to its start.
func ShortArg(a string) string {
	if r := []rune(a); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return a
}

// Exec chdirs to spec.Dir (when set), resolves the binary, and replaces
// the current process with the inherited environment. It only returns on
// error.
func Exec(spec Spec) error {
	return ExecEnv(spec, os.Environ())
}

// ExecEnv is Exec with an explicit environment.
func ExecEnv(spec Spec, env []string) error {
	if spec.Dir != "" {
		if err := os.Chdir(spec.Dir); err != nil {
			return fmt.Errorf("cannot cd to %s: %w", spec.Dir, err)
		}
	}
	bin := spec.Cmd
	if !filepath.IsAbs(bin) {
		resolved, err := exec.LookPath(bin)
		if err != nil {
			return fmt.Errorf("%s is not installed or not on PATH", bin)
		}
		bin = resolved
	}
	argv := append([]string{bin}, spec.Args...)
	return syscall.Exec(bin, argv, env)
}

// MergeEnv merges environment slices with last-write-wins semantics.
// Entries without '=' are ignored — env vars are always NAME=VALUE.
func MergeEnv(base []string, overlays ...[]string) []string {
	out := make([]string, 0, len(base))
	index := make(map[string]int, len(base))
	add := func(kv string) {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			return
		}
		item := name + "=" + value
		if i, ok := index[name]; ok {
			out[i] = item
			return
		}
		index[name] = len(out)
		out = append(out, item)
	}
	for _, kv := range base {
		add(kv)
	}
	for _, overlay := range overlays {
		for _, kv := range overlay {
			add(kv)
		}
	}
	return out
}

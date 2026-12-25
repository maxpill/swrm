// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package testenv keeps tests off the developer's real CLI homes.
package testenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// homeVars relocate a CLI's home away from $HOME.
var homeVars = []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "SWRM_USER_HOME"}

// secretVar reports a name that holds a credential (QWEN_API_KEY,
// ANTHROPIC_AUTH_TOKEN, …): a failing test that prints its env leaks it.
func secretVar(k string) bool {
	k = strings.ToUpper(k)
	for _, s := range []string{"API_KEY", "APIKEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return strings.HasSuffix(k, "_KEY")
}

// Isolate points HOME and SWRM_HOME at a fresh temp dir and clears every
// CLI-home override and credential variable; call it first in TestMain and
// the cleanup before exit.
func Isolate() (cleanup func()) {
	pinGoDirs()
	for _, k := range homeVars {
		_ = os.Unsetenv(k)
	}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); secretVar(k) {
			_ = os.Unsetenv(k)
		}
	}
	dir, err := os.MkdirTemp("", "swrm-test-home-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", dir)
	_ = os.Setenv("SWRM_HOME", filepath.Join(dir, ".config", "swrm"))
	_ = os.Setenv("SWRM_OFFLINE", "1")
	return func() { _ = os.RemoveAll(dir) }
}

// pinGoDirs keeps the go command's caches at their real paths before HOME moves.
// Under a temp HOME, go build would re-download every module into read-only files.
func pinGoDirs() {
	home, _ := os.UserHomeDir()
	cache, _ := os.UserCacheDir()
	conf, _ := os.UserConfigDir()
	for _, d := range []struct{ name, base, rel string }{
		{"GOPATH", home, "go"},
		{"GOCACHE", cache, "go-build"},
		{"GOENV", conf, filepath.Join("go", "env")},
	} {
		if os.Getenv(d.name) == "" && d.base != "" {
			_ = os.Setenv(d.name, filepath.Join(d.base, d.rel))
		}
	}
}

// Run is a whole TestMain: Isolate, run, clean up.
func Run(m *testing.M) int {
	cleanup := Isolate()
	defer cleanup()
	return m.Run()
}

// Filtered returns env without anything that could point a child process at
// the developer's real config or credentials: CLI homes, XDG dirs, swrm's own
// knobs and secret-named variables.
func Filtered(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "PATH", k == "TERM_PROGRAM",
			strings.HasPrefix(k, "CLAUDE_"), strings.HasPrefix(k, "CODEX_"),
			strings.HasPrefix(k, "XDG_"), strings.HasPrefix(k, "SWRM_"),
			strings.HasPrefix(k, "OPENCODE_"), strings.HasPrefix(k, "ANTHROPIC_"),
			secretVar(k):
			continue
		}
		out = append(out, kv)
	}
	return out
}

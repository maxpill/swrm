// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package testenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsolateKeepsTheGoCachesAtHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_HOME", "")
	t.Setenv("SWRM_OFFLINE", "")
	for _, k := range []string{"GOPATH", "GOCACHE", "GOENV", "XDG_CACHE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	cleanup := Isolate()
	defer cleanup()
	if got := os.Getenv("GOPATH"); got != filepath.Join(home, "go") {
		t.Errorf("GOPATH = %q, want it under the real home %s", got, home)
	}
	for _, k := range []string{"GOCACHE", "GOENV"} {
		if got := os.Getenv(k); !strings.HasPrefix(got, home+string(filepath.Separator)) {
			t.Errorf("%s = %q, want it under the real home %s", k, got, home)
		}
	}
}

func TestIsolateClearsCredentials(t *testing.T) {
	for _, k := range []string{"QWEN_API_KEY", "GH_TOKEN", "AWS_SECRET_ACCESS_KEY", "ANTHROPIC_AUTH_TOKEN", "FOO_KEY"} {
		t.Setenv(k, "sk-live")
	}
	t.Setenv("KEEP_ME", "1")
	cleanup := Isolate()
	defer cleanup()
	for _, k := range []string{"QWEN_API_KEY", "GH_TOKEN", "AWS_SECRET_ACCESS_KEY", "ANTHROPIC_AUTH_TOKEN", "FOO_KEY"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s survived Isolate: %q", k, v)
		}
	}
	if os.Getenv("KEEP_ME") != "1" {
		t.Error("Isolate cleared an unrelated variable")
	}
	if got := Filtered([]string{"QWEN_API_KEY=x", "LANG=C"}); len(got) != 1 || got[0] != "LANG=C" {
		t.Errorf("Filtered = %v", got)
	}
}

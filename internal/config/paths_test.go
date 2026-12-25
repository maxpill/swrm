// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwrmBinaryRespectsEnv(t *testing.T) {
	t.Setenv("SWRM_BIN", "/custom/bin/swrm")
	if got := SwrmBinary(); got != "/custom/bin/swrm" {
		t.Errorf("SwrmBinary() = %q, want /custom/bin/swrm", got)
	}
}

func TestSwrmBinaryAvoidsTempDirs(t *testing.T) {
	// If SWRM_BIN is not set, it should not return a temp directory path
	t.Setenv("SWRM_BIN", "")
	got := SwrmBinary()
	if strings.Contains(got, "/var/folders/") || strings.Contains(got, "go-build") {
		t.Errorf("SwrmBinary() returned temporary build path %q", got)
	}
	if filepath.Base(got) != "swrm" {
		t.Errorf("SwrmBinary() base name = %q, want swrm", filepath.Base(got))
	}
}

func TestUserHomePrefersTheRealHomeFromAProfileSession(t *testing.T) {
	t.Setenv("HOME", "/profile")
	t.Setenv("SWRM_USER_HOME", "/real/")
	if got, _ := UserHome(); got != "/real" {
		t.Errorf("UserHome() = %q, want /real", got)
	}
	t.Setenv("SWRM_USER_HOME", "relative")
	if got, _ := UserHome(); got != "/profile" {
		t.Errorf("a relative SWRM_USER_HOME was trusted: %q", got)
	}
}

// An agy session from before SWRM_USER_HOME still finds the real home.
func TestUserHomeFindsTheRealHomeInAnOlderProfileSession(t *testing.T) {
	real := t.TempDir()
	store := filepath.Join(real, ".config", "swrm")
	prev := accountHome
	accountHome = func() (string, error) { return real, nil }
	t.Cleanup(func() { accountHome = prev })
	t.Setenv("SWRM_USER_HOME", "")
	t.Setenv("SWRM_HOME", store)
	t.Setenv("HOME", filepath.Join(store, "accounts", "antigravity", "p"))
	if got, _ := UserHome(); got != real {
		t.Errorf("UserHome() = %q, want %q", got, real)
	}
	t.Setenv("SWRM_HOME", filepath.Join(t.TempDir(), "swrm"))
	t.Setenv("HOME", filepath.Join(os.Getenv("SWRM_HOME"), "accounts", "antigravity", "p"))
	if got, _ := UserHome(); got != os.Getenv("HOME") {
		t.Errorf("a store outside the account's home resolved to it: %q", got)
	}
}

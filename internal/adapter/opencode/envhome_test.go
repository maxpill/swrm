// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
	"github.com/maxpill/swrm/internal/config"
)

func placeFixture(t *testing.T, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(conformance.CopyTree(t, "testdata"), dst); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dst) })
}

func listedUnder(t *testing.T, a *Adapter, dirs ...string) {
	t.Helper()
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		found := false
		for _, s := range sessions {
			if strings.HasPrefix(s.SourcePath, d+string(filepath.Separator)) {
				found = true
			}
		}
		if !found {
			t.Errorf("no session listed from %s (got %d sessions)", d, len(sessions))
		}
	}
}

func TestNewIgnoresInheritedProfileConfigDir(t *testing.T) {
	userHome, _ := os.UserHomeDir()
	def := filepath.Join(userHome, ".local", "share", "opencode")
	profile := filepath.Join(config.Home(), "accounts", "opencode", "work")
	profileData := filepath.Join(profile, "opencode")
	placeFixture(t, def)
	placeFixture(t, profileData)
	t.Setenv("XDG_DATA_HOME", profile)
	a := New()
	if a.DataDir != def {
		t.Fatalf("DataDir = %q, want default %q", a.DataDir, def)
	}
	listedUnder(t, a, def, profileData)
}

func TestNewHonorsCustomConfigDir(t *testing.T) {
	userHome, _ := os.UserHomeDir()
	def := filepath.Join(userHome, ".local", "share", "opencode")
	custom := filepath.Join(t.TempDir(), "custom")
	customData := filepath.Join(custom, "opencode")
	placeFixture(t, def)
	placeFixture(t, customData)
	t.Setenv("XDG_DATA_HOME", custom)
	a := New()
	if a.DataDir != customData {
		t.Fatalf("DataDir = %q, want %q", a.DataDir, customData)
	}
	listedUnder(t, a, def, customData)
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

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
	def := filepath.Join(userHome, ".codex")
	profile := filepath.Join(config.Home(), "accounts", "codex", "work")
	placeFixture(t, def)
	placeFixture(t, profile)
	t.Setenv("CODEX_HOME", profile)
	a := New()
	if a.Home != def {
		t.Fatalf("Home = %q, want default %q", a.Home, def)
	}
	listedUnder(t, a, def, profile)
}

func TestNewHonorsCustomConfigDir(t *testing.T) {
	userHome, _ := os.UserHomeDir()
	def := filepath.Join(userHome, ".codex")
	custom := filepath.Join(t.TempDir(), "custom")
	placeFixture(t, def)
	placeFixture(t, custom)
	t.Setenv("CODEX_HOME", custom)
	a := New()
	if a.Home != custom {
		t.Fatalf("Home = %q, want %q", a.Home, custom)
	}
	listedUnder(t, a, def, custom)
}

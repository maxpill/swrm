// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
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
	def := filepath.Join(userHome, ".claude")
	profile := filepath.Join(config.Home(), "accounts", "claude", "work")
	placeFixture(t, def)
	placeFixture(t, profile)
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	a := New()
	if a.Home != def {
		t.Fatalf("Home = %q, want default %q", a.Home, def)
	}
	listedUnder(t, a, def, profile)
}

func TestNewHonorsCustomConfigDir(t *testing.T) {
	userHome, _ := os.UserHomeDir()
	def := filepath.Join(userHome, ".claude")
	custom := filepath.Join(t.TempDir(), "custom")
	placeFixture(t, def)
	placeFixture(t, custom)
	t.Setenv("CLAUDE_CONFIG_DIR", custom)
	a := New()
	if a.Home != custom {
		t.Fatalf("Home = %q, want %q", a.Home, custom)
	}
	listedUnder(t, a, def, custom)
}

func TestInheritedProfileConfigDirSessionsRecordTheirAccount(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "claude", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p.Home)
	placeFixture(t, p.Home)
	t.Setenv("CLAUDE_CONFIG_DIR", p.Home)
	sessions, err := New().ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Account != "work" {
		t.Fatalf("sessions = %+v, want one with Account work", sessions)
	}
}

func TestNewIgnoresInheritedProfileConfigDirOutsideAccounts(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	userHome, _ := os.UserHomeDir()
	def := filepath.Join(userHome, ".claude")
	profile := filepath.Join(t.TempDir(), "claude-work")
	if err := os.WriteFile(filepath.Join(config.Home(), "variants.toml"), []byte("[[variant]]\n  cli = \"claude\"\n  name = \"work\"\n  home = \""+profile+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	if a := New(); a.Home != def || a.otherHome != profile {
		t.Fatalf("Home = %q other = %q, want default %q", a.Home, a.otherHome, def)
	}
}

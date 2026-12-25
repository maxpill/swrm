// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A new agy profile is a fake HOME; without these links it runs with no
// rules, skills, MCP servers or guard hooks at all.
func TestAgyProfileLinksTheSharedConfigButKeepsItsOwnFiles(t *testing.T) {
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	for _, rel := range AgyShared {
		p := filepath.Join(realHome, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("global"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	profile := t.TempDir()
	own := filepath.Join(profile, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureProfileDotfiles(profile); err != nil {
		t.Fatal(err)
	}
	for _, rel := range AgyShared {
		dst := filepath.Join(profile, rel)
		if dst == own {
			if data, _ := os.ReadFile(dst); string(data) != "mine" {
				t.Errorf("profile's own %s was replaced", rel)
			}
			continue
		}
		if target, err := os.Readlink(dst); err != nil || target != filepath.Join(realHome, rel) {
			t.Errorf("%s: link %q, %v", rel, target, err)
		}
	}
}

func TestAgyProfileLaunchPointsSwrmAtTheRealStore(t *testing.T) {
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	t.Setenv("SWRM_HOME", "/real/swrm")
	env, err := ResolveEnv(&Variant{CLI: "antigravity", Name: "work", Home: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "SWRM_HOME=/real/swrm") || !strings.Contains(joined, "SWRM_USER_HOME="+realHome) {
		t.Fatalf("SWRM_HOME or SWRM_USER_HOME not set: %v", env)
	}
}

// Inside an agy profile session a profile still links the real home.
func TestAgyProfileLinksTheRealHomeFromInsideAnotherProfile(t *testing.T) {
	realHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(realHome, ".gitconfig"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SWRM_USER_HOME", realHome)
	profile := t.TempDir()
	if err := ensureProfileDotfiles(profile); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(profile, ".gitconfig")); err != nil || target != filepath.Join(realHome, ".gitconfig") {
		t.Fatalf(".gitconfig links to %q (%v), want the real home", target, err)
	}
}

// A git identity under ~/.config/git must reach an agy profile session, or its commits have no author.
func TestAgyProfileLinksTheGitConfigDir(t *testing.T) {
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	if err := os.MkdirAll(filepath.Join(realHome, ".config", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	if err := ensureProfileDotfiles(profile); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(profile, ".config", "git")); err != nil || target != filepath.Join(realHome, ".config", "git") {
		t.Errorf(".config/git links to %q (%v), want the real one", target, err)
	}
	if _, err := os.Lstat(filepath.Join(profile, ".config", "gh")); !os.IsNotExist(err) {
		t.Errorf("a .config/gh the real home lacks was linked: %v", err)
	}
	own := t.TempDir()
	if err := os.MkdirAll(filepath.Join(own, ".config", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureProfileDotfiles(own); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Readlink(filepath.Join(own, ".config", "git")); err == nil {
		t.Error("the profile's own .config/git was replaced by a link")
	}
}

// The profile's keychain commands get one HOME, the profile's, merged like
// SecurityCommand's rather than appended after the user's.
func TestProfileSecurityCommandSetsHomeOnce(t *testing.T) {
	t.Setenv("HOME", "/real")
	var homes []string
	for _, kv := range profileSecurityCommand(t.Context(), "/profile", "list-keychains").Env {
		if strings.HasPrefix(kv, "HOME=") {
			homes = append(homes, kv)
		}
	}
	if len(homes) != 1 || homes[0] != "HOME=/profile" {
		t.Errorf("HOME entries = %v, want only the profile's", homes)
	}
}

// An empty token is no credential: launching anyway runs on the default login.
func TestEmptyTokenAbortsTheLaunch(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin reads tokens from the login keychain")
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".swrm-token"), []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveEnv(&Variant{CLI: "claude", Name: "work", Home: home, TokenRef: "file"}, nil); err == nil {
		t.Fatal("an empty token must abort the launch")
	}
}

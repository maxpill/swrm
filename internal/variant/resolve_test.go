// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFileTokenWithoutHomeIsAnError(t *testing.T) {
	if _, err := fileToken("cursor", "w", ""); err == nil {
		t.Fatal("a token with no home to read it from must not resolve to an empty token")
	}
}

func TestFileTokenIsTrimmed(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".swrm-token"), []byte("  tok-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := fileToken("cursor", "w", home)
	if err != nil || got != "tok-123" {
		t.Fatalf("token = %q, err %v", got, err)
	}
}

func TestResolvePrecedence(t *testing.T) {
	testHome(t)
	s, _ := Load()
	for _, name := range []string{"def", "bound", "explicit"} {
		if _, err := s.Add(Variant{CLI: "claude", Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDefault("claude", "def"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Bind(root, "claude", "bound"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, cli, explicit, cwd, want string
	}{
		{"explicit beats binding and default", "claude", "explicit", sub, "explicit"},
		{"binding beats default", "claude", "", sub, "bound"},
		{"default outside the bound tree", "claude", "", t.TempDir(), "def"},
		{"standard when nothing else applies", "codex", "", sub, "standard"},
	}
	for _, c := range cases {
		v, err := s.Resolve(c.cli, c.explicit, c.cwd)
		if err != nil || v.Name != c.want {
			t.Errorf("%s: got %v, err %v; want %s", c.name, v, err, c.want)
		}
	}
}

func TestResolveRefusesABindingToAMissingVariant(t *testing.T) {
	testHome(t)
	s, _ := Load()
	root := t.TempDir()
	s.Projects[root] = map[string]string{"claude": "gone"}
	if v, err := s.Resolve("claude", "", root); err == nil {
		t.Fatalf("resolved to %+v instead of failing", v)
	}
}

func TestRemovePrunesBindingsAndFailover(t *testing.T) {
	testHome(t)
	s, _ := Load()
	for _, n := range []string{"a", "b", "c"} {
		if _, err := s.Add(Variant{CLI: "claude", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	if err := Update(func(f *Store) error {
		v, _ := f.Find("claude", "a")
		v.Failover = []string{"b", "c"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := s.Bind(root, "claude", "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("claude", "b"); err != nil {
		t.Fatal(err)
	}
	s2, _ := Load()
	if len(s2.Projects) != 0 {
		t.Errorf("binding to a removed variant survived: %v", s2.Projects)
	}
	a, _ := s2.Find("claude", "a")
	if !slices.Equal(a.Failover, []string{"c"}) {
		t.Errorf("failover = %v, want [c]", a.Failover)
	}
	if _, err := s2.Resolve("claude", "", root); err != nil {
		t.Errorf("resolve after removal: %v", err)
	}
}

func TestAntigravitySwitchRemovesFilesTheNewProfileLacks(t *testing.T) {
	dir := testHome(t)
	gemini := filepath.Join(dir, ".gemini")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(gemini, name))
		return err == nil
	}
	write(filepath.Join(gemini, "oauth_creds.json"), "orig")
	write(filepath.Join(gemini, "unrelated.txt"), "keep")

	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write(filepath.Join(a, ".gemini", "oauth_creds.json"), "A")
	write(filepath.Join(a, ".gemini", "google_accounts.json"), "A")
	write(filepath.Join(b, ".gemini", "oauth_creds.json"), "B")

	s, _ := Load()
	for name, home := range map[string]string{"a": a, "b": b} {
		if _, err := s.Add(Variant{CLI: "antigravity", Name: name, Home: home}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Switch("antigravity", "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "b"); err != nil {
		t.Fatal(err)
	}
	if exists("google_accounts.json") {
		t.Error("A's google_accounts.json survived switching to B, which has none")
	}
	if err := s.Switch("antigravity", "standard"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(gemini, "oauth_creds.json")); string(got) != "orig" {
		t.Errorf("oauth_creds.json = %q, want orig", got)
	}
	if exists("google_accounts.json") {
		t.Error("restore left a profile file that was not in the original")
	}
	if !exists("unrelated.txt") {
		t.Error("a file outside the managed set was deleted")
	}
}

// A partial backup must be redone, never trusted: switching back would delete what it lacks.
func TestAPartialAntigravityBackupIsRedone(t *testing.T) {
	dir := testHome(t)
	gemini := filepath.Join(dir, ".gemini")
	orig := map[string]string{"oauth_creds.json": "orig", "google_accounts.json": "orig-g", "state.json": "orig-s"}
	for name, body := range orig {
		if err := os.MkdirAll(gemini, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gemini, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prof := filepath.Join(dir, "prof")
	if err := os.MkdirAll(filepath.Join(prof, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prof, ".gemini", "oauth_creds.json"), []byte("P"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "antigravity", Name: "p", Home: prof}); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(gemini, "state.json")
	if err := os.Chmod(state, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "p"); err == nil {
		t.Fatal("switch succeeded with state.json unreadable")
	}
	if err := os.Chmod(state, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "p"); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "standard"); err != nil {
		t.Fatal(err)
	}
	for name, body := range orig {
		if got, _ := os.ReadFile(filepath.Join(gemini, name)); string(got) != body {
			t.Errorf("%s = %q after switching back, want %q", name, got, body)
		}
	}
}

// A truncated manifest counts as no backup.
func TestATruncatedAntigravityManifestIsNoBackup(t *testing.T) {
	testHome(t)
	backup := antigravityBackupDir()
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, antigravityManifest), []byte(`["oauth_`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAntigravityGlobal(); err != nil {
		t.Fatalf("restore over a truncated manifest: %v", err)
	}
}

// An unreadable profile credential must fail the switch, never leave ~/.gemini half one login.
func TestCopyAntigravityFilesFailsOnAnUnreadableCredential(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	cred := filepath.Join(src, "oauth_creds.json")
	if err := os.WriteFile(cred, []byte("B"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cred, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "oauth_creds.json"), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mirrorAntigravityFiles(src, dst); err == nil {
		t.Error("switch succeeded with the profile's credential unreadable")
	}
}

func TestResolveFindsABindingAcrossASymlink(t *testing.T) {
	testHome(t)
	s, _ := Load()
	for _, n := range []string{"def", "bound"} {
		if _, err := s.Add(Variant{CLI: "claude", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDefault("claude", "def"); err != nil {
		t.Fatal(err)
	}
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := s.Bind(real, "claude", "bound"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Resolve("claude", "", link); err != nil || v.Name != "bound" {
		t.Errorf("through the link: %v, %v; want bound", v, err)
	}
}

// A backup without a manifest may be the only copy of the login; it must never be deleted.
func TestABackupWithoutAManifestIsNeverDeleted(t *testing.T) {
	dir := testHome(t)
	backup := antigravityBackupDir()
	prof := filepath.Join(dir, "prof")
	for path, body := range map[string]string{
		filepath.Join(backup, "oauth_creds.json"):          "ORIGINAL",
		filepath.Join(dir, ".gemini", "oauth_creds.json"):  "A",
		filepath.Join(prof, ".gemini", "oauth_creds.json"): "B",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RestoreAntigravityGlobal(); err == nil || !strings.Contains(err.Error(), backup) {
		t.Errorf("restore = %v, want an error naming the backup", err)
	}
	if err := SyncAntigravityToGlobal(prof); err != nil {
		t.Fatal(err)
	}
	aside, _ := filepath.Glob(filepath.Join(filepath.Dir(backup), "antigravity-gemini.no-manifest-*", "oauth_creds.json"))
	if len(aside) != 1 {
		t.Fatalf("the old backup is gone: %v", aside)
	}
	if got, _ := os.ReadFile(aside[0]); string(got) != "ORIGINAL" {
		t.Errorf("kept backup = %q", got)
	}
}

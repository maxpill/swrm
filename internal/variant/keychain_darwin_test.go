// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func keychainSearchList(t *testing.T, home string) []string {
	t.Helper()
	cmd := exec.Command("security", "list-keychains", "-d", "user")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for line := range strings.Lines(string(out)) {
		if p := strings.Trim(strings.TrimSpace(line), `"`); p != "" {
			resolved, _ := filepath.EvalSymlinks(p)
			list = append(list, resolved)
		}
	}
	return list
}

func runSecurity(t *testing.T, home string, args ...string) {
	t.Helper()
	cmd := exec.Command("security", args...)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("security %v: %v %s", args, err, out)
	}
}

// An antigravity profile must not see the user's agy login (one keychain item
// shared by every HOME that reaches it), yet regains the user's keychain once
// it holds a login of its own.
func TestProfileKeychainIsolatesAgyLogin(t *testing.T) {
	if _, err := exec.LookPath("security"); err != nil {
		t.Skip("no security tool")
	}
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	realHome := filepath.Join(tmp, "real")
	profile := filepath.Join(tmp, "profile")
	realDir := filepath.Join(realHome, "Library", "Keychains")
	_ = os.MkdirAll(realDir, 0o700)
	_ = os.MkdirAll(filepath.Join(profile, "Library"), 0o755)
	realKC := filepath.Join(realDir, "login.keychain-db")
	runSecurity(t, realHome, "create-keychain", "-p", "", realKC)
	if err := os.Symlink(realDir, filepath.Join(profile, "Library", "Keychains")); err != nil {
		t.Fatal(err)
	}

	if err := ensureProfileKeychain(profile, realHome); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(profile, "Library", "Keychains")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the shared Keychains link must be replaced by a directory: %v", err)
	}
	profileKC := filepath.Join(profile, "Library", "Keychains", "swrm.keychain-db")
	if got := keychainSearchList(t, profile); len(got) == 0 || got[0] != profileKC || slices.Contains(got, realKC) {
		t.Fatalf("before an agy login the profile searches %v, want only %s", got, profileKC)
	}

	runSecurity(t, profile, "add-generic-password", "-s", "gemini", "-a", "antigravity", "-w", "x", profileKC)
	if err := ensureProfileKeychain(profile, realHome); err != nil {
		t.Fatal(err)
	}
	if got := keychainSearchList(t, profile); len(got) < 2 || got[0] != profileKC || got[1] != realKC {
		t.Fatalf("after an agy login the profile searches %v, want %s then %s", got, profileKC, realKC)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/config"
)

// fakeKeychain stands in for security(1): one file per service, and the HOME
// each write ran under in home.
func fakeKeychain(t *testing.T) (dir string) {
	t.Helper()
	bin, dir := t.TempDir(), t.TempDir()
	script := `#!/bin/sh
if [ "$1" = "-i" ]; then
  printf '%s' "$HOME" > '` + dir + `/home'
  read -r line
  svc=$(printf '%s' "$line" | /usr/bin/sed 's/.*-s "\([^"]*\)".*/\1/')
  printf '%s' "$line" | /usr/bin/sed 's/.*-w "\([^"]*\)".*/\1/' > "` + dir + `/$svc"
  exit 0
fi
exec /bin/cat "` + dir + `/$3"
`
	if err := os.WriteFile(filepath.Join(bin, "security"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return dir
}

func TestSetTokenWritesTheRealHomesKeychain(t *testing.T) {
	testHome(t)
	dir, realHome := fakeKeychain(t), t.TempDir()
	t.Setenv("HOME", filepath.Join(realHome, "profile"))
	t.Setenv(config.UserHomeEnv, realHome)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "w"})
	if err := s.SetToken("claude", "w", "tok"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "home")); string(got) != realHome {
		t.Errorf("security -i ran with HOME=%q, want %q", got, realHome)
	}
}

// The item is keyed by name: renamed without it, the profile could not launch,
// and a new profile under the old name would overwrite its token.
func TestRenameCarriesTheToken(t *testing.T) {
	testHome(t)
	fakeKeychain(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a"})
	if err := s.SetToken("claude", "a", "tok-a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("claude", "a", "b"); err != nil {
		t.Fatal(err)
	}
	v, _ := s.Find("claude", "b")
	if v.TokenRef != "keychain:swrm:claude:b" {
		t.Errorf("token ref = %q", v.TokenRef)
	}
	if tok, err := ResolveToken(v.CLI, v.Name, v.TokenRef, v.Home); err != nil || tok != "tok-a" {
		t.Errorf("token = %q, %v", tok, err)
	}
}

func TestRenameStopsWhenTheTokenCannotBeRead(t *testing.T) {
	testHome(t)
	fakeKeychain(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a", TokenRef: "keychain:swrm:claude:a", Home: DefaultHome("claude", "a")})
	if err := s.Rename("claude", "a", "b"); err == nil {
		t.Fatal("renamed without its token")
	}
	got, _ := Load()
	if _, ok := got.Find("claude", "a"); !ok {
		t.Error("the profile lost its name to a failed rename")
	}
}

// A locked keychain's unlock prompt must not hold variants.toml's lock.
func TestSetTokenGivesUpOnAKeychainThatDoesNotAnswer(t *testing.T) {
	testHome(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "security"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	old := keychainTimeout
	keychainTimeout = 300 * time.Millisecond
	t.Cleanup(func() { keychainTimeout = old })
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "w"})
	start := time.Now()
	if err := s.SetToken("claude", "w", "tok"); err == nil {
		t.Fatal("stored a token the keychain never took")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("SetToken waited %s on the keychain", d)
	}
}

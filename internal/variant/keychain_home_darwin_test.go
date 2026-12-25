// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/config"
)

// Inside an agy profile session HOME is the profile's, whose default keychain
// is its own: a variant token lives in the user's keychain.
func TestResolveTokenAsksTheRealHomesKeychain(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "security"), []byte("#!/bin/sh\nprintf '%s\\n' \"$HOME\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	real := t.TempDir()
	t.Setenv("HOME", filepath.Join(real, "profile"))
	t.Setenv(config.UserHomeEnv, real)
	got, err := ResolveToken("claude", "w", "keychain:swrm:claude:w", "")
	if err != nil || got != real {
		t.Fatalf("security ran with HOME=%q (%v), want %q", got, err, real)
	}
}

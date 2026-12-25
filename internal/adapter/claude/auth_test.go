// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestParseAuthStatus(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      adapter.Auth
	}{
		{"subscription with a tier", `{"loggedIn":true,"authMethod":"claude.ai","email":"a@example.com","orgId":"o-1","orgName":"A's org","subscriptionType":"max","planTier":"max_5x","loginExpiresAt":"2026-12-25T06:06:42.073Z"}`,
			adapter.Auth{SignedIn: true, Account: "a@example.com", Org: "A's org", OrgID: "o-1", Plan: "max 5x", Expires: time.Date(2026, 12, 25, 6, 6, 42, 73e6, time.UTC)}},
		{"a tier that says nothing", `{"loggedIn":true,"email":"a@example.com","subscriptionType":"team","planTier":"other","loginExpiresAt":null}`,
			adapter.Auth{SignedIn: true, Account: "a@example.com", Plan: "team"}},
		{"a token has no e-mail", `{"loggedIn":true,"authMethod":"oauth_token"}`,
			adapter.Auth{SignedIn: true, Detail: "oauth_token"}},
		{"signed out", `{"loggedIn":false,"authMethod":"none","loginExpiresAt":null}`, adapter.Auth{}},
	} {
		got, err := parseAuthStatus([]byte(tc.out))
		if err != nil || got != tc.want {
			t.Errorf("%s: %+v %v, want %+v", tc.name, got, err, tc.want)
		}
	}
	for _, out := range []string{"", "error: unknown command 'auth'", `{}`} {
		if _, err := parseAuthStatus([]byte(out)); err == nil {
			t.Errorf("%q read as an answer", out)
		}
	}
}

// Signed out is exit 1 with the JSON still on stdout; a build without the
// command is exit 1 with none, and must not read as signed out.
func TestAuthStatusTellsSignedOutFromUnknown(t *testing.T) {
	bin := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+body+"\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	write(`echo "{\"loggedIn\":false,\"home\":\"$CLAUDE_CONFIG_DIR\"}"`)
	if got, err := New().AuthStatus(t.Context(), os.Environ()); err != nil || got.SignedIn {
		t.Errorf("signed out: %+v %v", got, err)
	}
	write("echo 'unknown command' >&2")
	if _, err := New().AuthStatus(t.Context(), os.Environ()); err == nil {
		t.Error("a build without the command read as signed out")
	}
}

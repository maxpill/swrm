// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"strings"
	"testing"
)

// Only claude and cursor read a token from the environment; a TokenRef on any
// other CLI would resolve a secret and then silently drop it.
func TestResolveEnvRefusesATokenWithNoVariable(t *testing.T) {
	testHome(t)
	t.Setenv("PATH", t.TempDir()) // no keychain lookup may run
	_, err := ResolveEnv(&Variant{CLI: "codex", Name: "x", TokenRef: "keychain:swrm:codex:x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "codex@x") || !strings.Contains(err.Error(), "reads no token") {
		t.Fatalf("err = %v", err)
	}
}

// An env error names the profile, never the entry: the entry is often a key.
func TestEnvErrorsNameTheProfileNotTheEntry(t *testing.T) {
	testHome(t)
	for _, list := range []string{"bad-name=sk-secret-value-123", "sk-secret-value-123"} {
		_, err := ParseEnvList(list)
		if err == nil || strings.Contains(err.Error(), "sk-secret-value-123") {
			t.Errorf("%q: err = %v", list, err)
		}
	}
	if _, err := ParseEnvList("NOEQUALS"); err == nil || strings.Contains(err.Error(), "NOEQUALS") {
		t.Errorf("an entry without = must not be echoed, it may be a secret: %v", err)
	}
	_, err := ResolveEnv(&Variant{CLI: "claude", Name: "x", Env: []string{"bad name=sk-secret-value-123"}}, nil)
	if err == nil || strings.Contains(err.Error(), "sk-secret-value-123") || strings.Contains(err.Error(), "bad name") || !strings.Contains(err.Error(), "claude@x") {
		t.Errorf("ResolveEnv err = %v", err)
	}
}

func TestEnvEntryWithoutEqualsNeverEchoesItself(t *testing.T) {
	err := envEntryErr("sk_live_ABC123")
	if err == nil || strings.Contains(err.Error(), "sk_live_ABC123") {
		t.Errorf("err = %v, want one that does not echo the entry", err)
	}
	// The part before "=" of a pasted base64 key is most of the key.
	for _, entry := range []string{"BAD NAME=secret", "c2stYW50+abc/def=="} {
		err := envEntryErr(entry)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "BAD NAME") || strings.Contains(err.Error(), "c2stYW50") {
			t.Errorf("%q: err = %v, want one that echoes no part of the entry", entry, err)
		}
		if err != nil && !strings.Contains(err.Error(), "digit") {
			t.Errorf("%q: err = %v, want it to say what a name may hold", entry, err)
		}
	}
}

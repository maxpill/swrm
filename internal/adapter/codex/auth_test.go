// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestParseLoginStatus(t *testing.T) {
	for _, tc := range []struct {
		out  string
		code int
		want adapter.Auth
		err  bool
	}{
		{"\nLogged in using ChatGPT\n", 0, adapter.Auth{SignedIn: true, Detail: "ChatGPT"}, false},
		{"Logged in using an API key - sk-proj-***ABCDE", 0, adapter.Auth{SignedIn: true, Detail: "an API key"}, false},
		{"Not logged in", 1, adapter.Auth{}, false},
		{"error: unrecognized subcommand", 2, adapter.Auth{}, true},
	} {
		got, err := parseLoginStatus(tc.out, tc.code)
		if got != tc.want || (err != nil) != tc.err {
			t.Errorf("%q: %+v %v", tc.out, got, err)
		}
	}
}

func TestAuthStatusNamesTheAccountOfTheLaunchedHome(t *testing.T) {
	bin, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho 'Logged in using ChatGPT' >&2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	claims := `{"email":"a@example.com","https://api.openai.com/auth":{"chatgpt_plan_type":"pro","chatgpt_account_id":"acc-1","organizations":[{"title":"Other"},{"title":"Personal","is_default":true}]}}`
	token := "h." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".s"
	env := append(os.Environ(), "CODEX_HOME="+home)

	if got, err := New().AuthStatus(t.Context(), env); err != nil || got != (adapter.Auth{SignedIn: true, Detail: "ChatGPT"}) {
		t.Errorf("a login in the keyring: %+v %v", got, err)
	}
	for body, want := range map[string]adapter.Auth{
		`{"tokens":{"id_token":"` + token + `"}}`: {SignedIn: true, Account: "a@example.com", Org: "Personal", OrgID: "acc-1", Plan: "pro"},
		`{"tokens":{"id_token":"not.a~.jwt"}}`:    {SignedIn: true, Detail: "ChatGPT"},
		`{"OPENAI_API_KEY":"x"}`:                  {SignedIn: true, Detail: "ChatGPT"},
	} {
		if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := New().AuthStatus(t.Context(), env); err != nil || got != want {
			t.Errorf("%s: %+v %v, want %+v", body, got, err, want)
		}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// AuthStatus asks codex whether it is signed in, and reads who from the ID
// token beside it: the command names only the method.
func (a *Adapter) AuthStatus(ctx context.Context, env []string) (adapter.Auth, error) {
	bin, _ := a.binary()
	out, errOut, code, err := adapter.StatusOutput(ctx, env, bin, "login", "status")
	if err != nil {
		return adapter.Auth{}, err
	}
	auth, err := parseLoginStatus(out+"\n"+errOut, code)
	if err != nil || !auth.SignedIn {
		return auth, err
	}
	// No auth.json means the login is in the OS keyring, which swrm does not open.
	if data, err := os.ReadFile(filepath.Join(a.homeFor(env), "auth.json")); err == nil {
		addIdentity(&auth, data)
	}
	return auth, nil
}

// parseLoginStatus reads "Logged in using ChatGPT" (exit 0) or "Not logged in"
// (exit 1), both on stderr. Verified against 0.179.0.
func parseLoginStatus(text string, code int) (adapter.Auth, error) {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "Not logged in") {
			return adapter.Auth{}, nil
		}
		if how, ok := strings.CutPrefix(l, "Logged in using "); ok {
			how, _, _ = strings.Cut(how, " - ") // an API key's tail follows
			return adapter.Auth{SignedIn: true, Detail: how}, nil
		}
	}
	return adapter.Auth{}, fmt.Errorf("codex login status exited %d without saying", code)
}

// addIdentity fills in the account from auth.json's ID token, whose payload is
// plain base64 JSON. It is read, not trusted: nothing is decided on it.
func addIdentity(auth *adapter.Auth, data []byte) {
	var f struct {
		Tokens struct {
			IDToken string `json:"id_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	parts := strings.Split(f.Tokens.IDToken, ".")
	if len(parts) != 3 {
		return
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return
	}
	var claims struct {
		Email string `json:"email"`
		Auth  struct {
			Plan          string `json:"chatgpt_plan_type"`
			AccountID     string `json:"chatgpt_account_id"`
			Organizations []struct {
				Title   string `json:"title"`
				Default bool   `json:"is_default"`
			} `json:"organizations"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Email == "" {
		return
	}
	auth.Account, auth.Detail, auth.Plan, auth.OrgID = claims.Email, "", claims.Auth.Plan, claims.Auth.AccountID
	for _, o := range claims.Auth.Organizations {
		if o.Default {
			auth.Org = o.Title
		}
	}
}

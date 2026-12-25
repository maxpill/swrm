// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/config"
)

// OpenCodeStateHome is an OpenCode profile's XDG_STATE_HOME: OpenCode 2 finds
// its background service in $XDG_STATE_HOME/opencode/service.json, so a
// profile sharing the default one shares the default account's service.
func OpenCodeStateHome(home string) string { return filepath.Join(home, "state") }

// TokenEnv names the variable cli reads a stored token from; "" when it reads none.
func TokenEnv(cli string) string {
	return map[string]string{"claude": "CLAUDE_CODE_OAUTH_TOKEN", "cursor": "CURSOR_API_KEY"}[cli]
}

// TokenEnvMarker names the variable a TokenRef token was set in, so a launch
// from inside that session can tell swrm's token from one the user exported.
const TokenEnvMarker = "SWRM_TOKEN_ENV"

// EnvMarker lists the names a variant's Env set, so a launch from inside that
// session drops them instead of carrying a provider's base URL and key along.
const EnvMarker = "SWRM_VARIANT_ENV"

// ResolveEnv returns the full environment overrides for launching with a variant:
// 1. Config home isolation environment (CLAUDE_CONFIG_DIR, CODEX_HOME, etc.)
// 2. Token / Keychain credentials
// 3. Variant env key-value pairs with $VAR shell expansions.
func ResolveEnv(v *Variant, getenv func(string) string) ([]string, error) {
	if v == nil || v.IsStandard {
		return nil, nil
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	var overrides []string
	set := func(k, val string) { overrides = append(overrides, k+"="+val) }

	// 1. Home isolation
	if v.Home != "" {
		switch v.CLI {
		case "claude":
			set("CLAUDE_CONFIG_DIR", v.Home)
		case "codex":
			set("CODEX_HOME", v.Home)
		case "opencode":
			set("XDG_DATA_HOME", v.Home)
			set("XDG_STATE_HOME", OpenCodeStateHome(v.Home))
		case "antigravity":
			set("HOME", v.Home)
			// swrm run inside the session must find the real store, not one under the profile HOME.
			set("SWRM_HOME", config.Home())
			if real, err := config.UserHome(); err == nil {
				set(config.UserHomeEnv, real)
			}
			if err := ensureProfileDotfiles(v.Home); err != nil {
				return overrides, fmt.Errorf("profile %s@%s: keychain: %w", v.CLI, v.Name, err)
			}
		}
	}

	// 2. Keychain Token resolution
	if v.TokenRef != "" {
		name := TokenEnv(v.CLI)
		if name == "" {
			return overrides, fmt.Errorf("profile %s@%s has a token, but %s reads no token from the environment — remove its token_ref", v.CLI, v.Name, v.CLI)
		}
		tok, err := ResolveToken(v.CLI, v.Name, v.TokenRef, v.Home)
		if err != nil {
			return overrides, err
		}
		if strings.TrimSpace(tok) == "" {
			return overrides, fmt.Errorf("profile %s@%s: its token (%s) is empty", v.CLI, v.Name, v.TokenRef)
		}
		set(name, tok)
		set(TokenEnvMarker, name)
	}

	// 3. Custom Env entries with $VAR expansion
	var names []string
	for _, kv := range v.Env {
		if err := envEntryErr(kv); err != nil {
			return overrides, fmt.Errorf("profile %s@%s: %w", v.CLI, v.Name, err)
		}
		name, val, _ := strings.Cut(kv, "=")
		if ref, isRef := strings.CutPrefix(val, "$"); isRef {
			if braced, ok := strings.CutPrefix(ref, "{"); ok && strings.HasSuffix(braced, "}") {
				ref = strings.TrimSuffix(braced, "}")
			}
			resolved := getenv(ref)
			if resolved == "" {
				return overrides, fmt.Errorf("profile %s@%s: %s references $%s, which is not set in shell", v.CLI, v.Name, name, ref)
			}
			val = resolved
		}
		set(name, val)
		names = append(names, name)
	}
	if len(names) > 0 {
		set(EnvMarker, strings.Join(names, ","))
	}

	return overrides, nil
}

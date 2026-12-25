// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package launch

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

// AccountDropped are the names Claude Code ranks above an account's own login
// or that send it to another address; a claude account launch drops them from
// the inherited env (its own Env and --env still set them).
var AccountDropped = []string{
	"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	"ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID",
}

// Env is the one place launch precedence lives: base environment, then the
// variant's overlay (home isolation, token, Env), then explicit --env
// overrides last. A variant whose env cannot be resolved is an error — the
// launch must abort rather than run on the default provider or account.
func Env(base []string, v *variant.Variant, overrides []string) ([]string, error) {
	// A token swrm set for the session it runs in is that variant's account; a variant with a TokenRef sets its own below.
	if injected := lookup(base, variant.TokenEnvMarker); injected == "CLAUDE_CODE_OAUTH_TOKEN" || injected == "CURSOR_API_KEY" {
		base = slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
			return strings.HasPrefix(kv, injected+"=") || strings.HasPrefix(kv, variant.TokenEnvMarker+"=")
		})
	}
	// A preset's Env belongs to the session swrm launched it in; a variant with Env sets its own below.
	if names := lookup(base, variant.EnvMarker); names != "" {
		drop := map[string]bool{variant.EnvMarker: true}
		for _, n := range strings.Split(names, ",") {
			drop[n] = n != "PATH" && n != "HOME"
		}
		base = slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return drop[name]
		})
	}
	// An inherited profile home belongs to the session swrm runs in; a variant with a home sets its own below.
	base = slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		name, val, _ := strings.Cut(kv, "=")
		cli := map[string]string{"CLAUDE_CONFIG_DIR": "claude", "CODEX_HOME": "codex", "XDG_DATA_HOME": "opencode", "XDG_STATE_HOME": "opencode"}[name]
		if cli == "" {
			return false
		}
		homes := variant.ProfileHomes(cli)
		if name == "XDG_STATE_HOME" {
			for i, h := range homes {
				homes[i] = variant.OpenCodeStateHome(h)
			}
		}
		primary, _ := adapter.EnvHome(val, "", homes...)
		return primary == ""
	})
	// Inside an antigravity profile session HOME is the profile's; every other launch gets the real one back.
	if real := lookup(base, config.UserHomeEnv); filepath.IsAbs(real) {
		base = slices.DeleteFunc(base, func(kv string) bool {
			return strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, config.UserHomeEnv+"=")
		})
		base = append(base, "HOME="+real)
	}
	// A $VAR resolves against this launch's env, never a parent preset's leftovers.
	scope := process.MergeEnv(base, overrides)
	variantEnv, err := variant.ResolveEnv(v, func(name string) string { return lookup(scope, name) })
	// Claude Code prefers each of these to an account's own login, so one the shell exports would run on the shell's.
	if v != nil && v.CLI == "claude" && (v.Home != "" || v.TokenRef != "") {
		base = slices.DeleteFunc(base, func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return slices.Contains(AccountDropped, name)
		})
	}
	return process.MergeEnv(base, variantEnv, overrides), err
}

func lookup(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// Prepare resolves which variant a launch of cli uses (explicit name, project
// binding, default, standard) and builds its environment. pick, when set, may
// swap an implicitly chosen variant (failover); explicit is true when the
// caller named one.
func Prepare(vs *variant.Store, cli, name, cwd string, overrides []string, pick func(v *variant.Variant, explicit bool) *variant.Variant) (*variant.Variant, []string, error) {
	v, err := vs.Resolve(cli, name, cwd)
	if err != nil {
		return nil, nil, err
	}
	if pick != nil {
		v = pick(v, name != "")
	}
	env, err := Env(os.Environ(), v, overrides)
	if err != nil {
		return v, nil, err
	}
	return v, env, nil
}

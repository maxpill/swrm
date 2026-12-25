// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package account answers questions about the login behind a variant: the
// environment it runs in, who is signed in there, how much of the plan is
// used, and which account to fall back to.
package account

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/variant"
)

// EnvErr is the environment a launch of v gets. The error reports that a
// declared token or $VAR could not be resolved; callers that launch must abort
// on it rather than run under the default login.
func EnvErr(v *variant.Variant) ([]string, error) {
	return launch.Env(os.Environ(), v, nil)
}

// homeVars are the env vars that relocate each CLI's session home.
var homeVars = map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "opencode": "XDG_DATA_HOME"}

// ResumeEnv is the environment for reopening a session found in the profile
// named account, or for account "" in whichever non-profile home holds
// source. Resuming under any other home makes the CLI report that the
// conversation does not exist.
func ResumeEnv(cli, account, source string) ([]string, error) {
	if account == "" {
		return defaultHomeEnv(cli, source, nil)
	}
	store, err := variant.Load()
	if err != nil {
		return nil, err
	}
	v, ok := store.Find(cli, account)
	if !ok {
		return nil, fmt.Errorf("session belongs to %s@%s, which is no longer a configured profile", cli, account)
	}
	return EnvErr(v)
}

// defaultHomeEnv launches v (nil is the standard variant) in the non-profile
// home that holds source.
func defaultHomeEnv(cli, source string, v *variant.Variant) ([]string, error) {
	base := os.Environ()
	var overrides []string
	if name := homeVars[cli]; name != "" && source != "" {
		if val := os.Getenv(name); val != "" {
			base = slices.DeleteFunc(slices.Clone(base), func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
			if adapter.UnderDir(source, val) {
				overrides = []string{name + "=" + val}
			}
		}
	}
	return launch.Env(base, v, overrides)
}

// SessionEnv is the environment for reopening s: ResumeEnv, except that a
// session outside every profile whose model exactly one provider preset names
// runs on that preset. Its transcript records the model and not the variant,
// and the default login cannot serve another provider's model; it can serve
// every claude-* one, so those stay on it whatever a preset names.
func SessionEnv(s adapter.Session) ([]string, error) {
	if s.Account != "" {
		return ResumeEnv(s.CLI, s.Account, s.SourcePath)
	}
	preset, err := sessionPreset(s)
	if err != nil {
		return nil, err
	}
	if preset == nil {
		return ResumeEnv(s.CLI, "", s.SourcePath)
	}
	return defaultHomeEnv(s.CLI, s.SourcePath, preset)
}

// SessionProfile names the profile SessionEnv reopens s on.
func SessionProfile(s adapter.Session) string {
	if s.Account != "" {
		return s.Account
	}
	if preset, err := sessionPreset(s); err == nil && preset != nil {
		return preset.Name
	}
	return "standard"
}

// sessionPreset is the one provider preset that names s's model, or nil.
func sessionPreset(s adapter.Session) (*variant.Variant, error) {
	if s.Account != "" || s.Model == "" || strings.HasPrefix(s.Model, "claude-") {
		return nil, nil
	}
	vs, err := variant.Load()
	if err != nil {
		return nil, err
	}
	var preset *variant.Variant
	for i, v := range vs.Variants {
		// A variant with a home keeps its sessions there, so this one is not its.
		if v.CLI != s.CLI || v.Home != "" || !namesModel(v.Env, s.Model) {
			continue
		}
		if preset != nil {
			return nil, nil
		}
		preset = &vs.Variants[i]
	}
	return preset, nil
}

// namesModel reports whether an env value is model; Claude Code's [1m] suffix
// asks for a context size and never reaches the transcript.
func namesModel(env []string, model string) bool {
	return slices.ContainsFunc(env, func(kv string) bool {
		_, val, _ := strings.Cut(kv, "=")
		return strings.EqualFold(strings.TrimSuffix(val, "[1m]"), model)
	})
}

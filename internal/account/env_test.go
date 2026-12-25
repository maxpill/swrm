// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
)

// A token-only profile with no Home must still resolve its token, or it would launch on the default account.
func TestEnvErrResolvesATokenForAProfileWithoutHome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	p := &variant.Variant{CLI: "cursor", Name: "swrm-test-no-such-token", TokenRef: "keychain:swrm:cursor:swrm-test-no-such-token"}
	if _, err := EnvErr(p); err == nil {
		t.Fatal("an unresolvable token on a home-less profile went unreported")
	}
}

func TestResumeEnvPointsTheCLIAtTheHomeHoldingTheSession(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	home, _ := os.UserHomeDir()
	defSrc := filepath.Join(home, ".claude", "projects", "p", "s.jsonl")
	prof := filepath.Join(config.Home(), "accounts", "claude", "work")
	custom := t.TempDir()

	for _, inherited := range []string{prof, custom} {
		t.Setenv("CLAUDE_CONFIG_DIR", inherited)
		env, err := ResumeEnv("claude", "", defSrc)
		if err != nil || env == nil {
			t.Fatalf("env=%v err=%v", env, err)
		}
		for _, kv := range env {
			if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
				t.Errorf("default-home session resumed with %s", kv)
			}
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", custom)
	env, _ := ResumeEnv("claude", "", filepath.Join(custom, "projects", "p", "s.jsonl"))
	if !slices.Contains(env, "CLAUDE_CONFIG_DIR="+custom) {
		t.Error("session in the custom home lost CLAUDE_CONFIG_DIR")
	}
}

// A provider preset's session must resume on the preset, not on the default login.
func TestSessionEnvRunsAPresetsSessionOnThePreset(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	home, _ := os.UserHomeDir()
	src := filepath.Join(home, ".claude", "projects", "p", "s.jsonl")
	s := &variant.Store{Variants: []variant.Variant{
		{CLI: "claude", Name: "glm", Env: []string{"ANTHROPIC_BASE_URL=https://glm", "ANTHROPIC_AUTH_TOKEN=$SWRM_TEST_GLM", "ANTHROPIC_MODEL=glm-5[1m]", "ANTHROPIC_SMALL_FAST_MODEL=glm-air"}},
		{CLI: "claude", Name: "mm", Env: []string{"ANTHROPIC_BASE_URL=https://mm", "ANTHROPIC_MODEL=minimax-m3"}},
		{CLI: "claude", Name: "mm2", Env: []string{"ANTHROPIC_BASE_URL=https://mm2", "ANTHROPIC_MODEL=minimax-m3"}},
		{CLI: "claude", Name: "homed", Home: t.TempDir(), Env: []string{"ANTHROPIC_BASE_URL=https://homed", "ANTHROPIC_MODEL=homed-1"}},
		{CLI: "claude", Name: "haiku", Env: []string{"ANTHROPIC_BASE_URL=https://proxy", "ANTHROPIC_MODEL=claude-haiku-5-5"}},
		{CLI: "codex", Name: "cx", Env: []string{"ANTHROPIC_BASE_URL=https://cx", "MODEL=codex-only"}},
	}}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	baseURL := func(env []string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "ANTHROPIC_BASE_URL="); ok {
				return v
			}
		}
		return ""
	}

	if _, err := SessionEnv(adapter.Session{CLI: "claude", Model: "glm-5", SourcePath: src}); err == nil || !strings.Contains(err.Error(), "$SWRM_TEST_GLM") {
		t.Errorf("err = %v, want the unset variable named", err)
	}
	t.Setenv("SWRM_TEST_GLM", "k")
	for model, want := range map[string]string{
		"glm-5": "https://glm", "GLM-5": "https://glm", "glm-air": "https://glm",
		"minimax-m3": "", "homed-1": "", "codex-only": "", "claude-opus-5-5": "", "claude-haiku-5-5": "", "": "",
	} {
		env, err := SessionEnv(adapter.Session{CLI: "claude", Model: model, SourcePath: src})
		if err != nil || env == nil || baseURL(env) != want {
			t.Errorf("model %q: base URL %q err %v, want %q", model, baseURL(env), err, want)
		}
	}

	// The session is in ~/.claude, whatever home swrm itself was started in.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(config.Home(), "accounts", "claude", "work"))
	env, err := SessionEnv(adapter.Session{CLI: "claude", Model: "glm-5", SourcePath: src})
	if err != nil || baseURL(env) != "https://glm" || slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") }) {
		t.Errorf("preset session kept an inherited home (err %v)", err)
	}
	if _, err := SessionEnv(adapter.Session{CLI: "claude", Account: "gone", Model: "glm-5", SourcePath: src}); err == nil {
		t.Error("a session of a deleted account fell through to a preset")
	}
}

func TestEnvErrIsolatesEachCLIInTheProfileHome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	for cli, key := range map[string]string{
		"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "opencode": "XDG_DATA_HOME", "antigravity": "HOME",
	} {
		home := filepath.Join(t.TempDir(), cli)
		t.Setenv(key, "/shell")
		env, err := EnvErr(&variant.Variant{CLI: cli, Name: "x", Home: home})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := adapter.EnvValue(env, key); got != home || slices.Contains(env, key+"=/shell") {
			t.Errorf("%s: %s = %q, want only %q", cli, key, got, home)
		}
	}
}

// A profile that declares a token but cannot produce one must not launch
// under the CLI's own login: the wrong account is worse than no launch.
func TestEnvErrReportsAnUnresolvableToken(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	env, err := EnvErr(&variant.Variant{CLI: "claude", Name: "work", Home: t.TempDir(), TokenRef: "keychain:swrm:claude:work"})
	if err == nil || !strings.Contains(err.Error(), "swrm profile token") {
		t.Errorf("err = %v, want the command that fixes it", err)
	}
	if _, ok := adapter.EnvValue(env, "CLAUDE_CODE_OAUTH_TOKEN"); ok {
		t.Error("an empty token was exported")
	}
	if _, err := EnvErr(&variant.Variant{CLI: "claude", Name: "personal", Home: t.TempDir()}); err != nil {
		t.Errorf("a profile without a token: %v", err)
	}
}

func TestSessionProfileNamesWhatSessionEnvRunsOn(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := &variant.Store{Variants: []variant.Variant{{CLI: "claude", Name: "mm", Env: []string{"ANTHROPIC_BASE_URL=https://mm", "ANTHROPIC_MODEL=minimax-m3"}}}}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sess adapter.Session
		want string
	}{
		{adapter.Session{CLI: "claude", Model: "minimax-m3"}, "mm"},
		{adapter.Session{CLI: "claude", Model: "claude-opus-5-6"}, "standard"},
		{adapter.Session{CLI: "claude", Account: "work", Model: "minimax-m3"}, "work"},
	} {
		if got := SessionProfile(c.sess); got != c.want {
			t.Errorf("SessionProfile(%+v) = %q, want %q", c.sess, got, c.want)
		}
	}
}

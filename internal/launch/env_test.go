// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package launch

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
)

func newStore(t *testing.T) *variant.Store {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnvPrecedenceBaseThenVariantThenOverrides(t *testing.T) {
	v := &variant.Variant{CLI: "claude", Name: "qwen", Env: []string{
		"ANTHROPIC_BASE_URL=https://variant", "ANTHROPIC_MODEL=variant", "ANTHROPIC_AUTH_TOKEN=$QWEN_API_KEY",
	}}
	got, err := Env(
		[]string{"ANTHROPIC_BASE_URL=shell", "ANTHROPIC_MODEL=shell", "PATH=/bin", "QWEN_API_KEY=secret"},
		v,
		[]string{"ANTHROPIC_BASE_URL=flag", "MAX_THINKING_TOKENS=32000"},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ANTHROPIC_BASE_URL=flag",
		"ANTHROPIC_MODEL=variant",
		"PATH=/bin",
		"QWEN_API_KEY=secret",
		"ANTHROPIC_AUTH_TOKEN=secret",
		variant.EnvMarker + "=ANTHROPIC_BASE_URL,ANTHROPIC_MODEL,ANTHROPIC_AUTH_TOKEN",
		"MAX_THINKING_TOKENS=32000",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestEnvStandardLeavesBaseUntouched(t *testing.T) {
	std := variant.StandardBlueprint("claude")
	got, err := Env([]string{"PATH=/bin"}, &std, nil)
	if err != nil || !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("got %v, err %v", got, err)
	}
}

func TestEnvUnsetShellVariableAborts(t *testing.T) {
	t.Setenv("SWRM_TEST_UNSET", "")
	v := &variant.Variant{CLI: "claude", Name: "x", Env: []string{"K=$SWRM_TEST_UNSET"}}
	if _, err := Env(nil, v, []string{"K=override"}); err == nil {
		t.Fatal("an unresolvable variant env must not launch, even with an override")
	}
}

func TestPrepareResolvesVariantAndAppliesOverridesLast(t *testing.T) {
	s := newStore(t)
	if _, err := s.Add(variant.Variant{CLI: "claude", Name: "mm", Env: []string{"ANTHROPIC_MODEL=mm"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTHROPIC_MODEL", "shell")
	v, env, err := Prepare(s, "claude", "mm", "", []string{"ANTHROPIC_MODEL=flag"}, nil)
	if err != nil || v.Name != "mm" {
		t.Fatalf("variant %v, err %v", v, err)
	}
	if !slices.Contains(env, "ANTHROPIC_MODEL=flag") || slices.Contains(env, "ANTHROPIC_MODEL=mm") {
		t.Errorf("--env must win: %v", env)
	}
	if !slices.Contains(env, "PATH="+os.Getenv("PATH")) {
		t.Error("inherited environment missing")
	}
}

func TestPrepareFailoverOnlyConsultedAndMarkedExplicitCorrectly(t *testing.T) {
	s := newStore(t)
	if _, err := s.Add(variant.Variant{CLI: "claude", Name: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(variant.Variant{CLI: "claude", Name: "b", Env: []string{"WHO=b"}}); err != nil {
		t.Fatal(err)
	}
	var sawExplicit []bool
	swap := func(v *variant.Variant, explicit bool) *variant.Variant {
		sawExplicit = append(sawExplicit, explicit)
		nv, _ := s.Find("claude", "b")
		return nv
	}
	v, env, err := Prepare(s, "claude", "", "", nil, swap)
	if err != nil || v.Name != "b" || !slices.Contains(env, "WHO=b") {
		t.Fatalf("variant %v env %v err %v", v, env, err)
	}
	if _, _, err := Prepare(s, "claude", "a", "", nil, swap); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sawExplicit, []bool{false, true}) {
		t.Errorf("explicit flags = %v", sawExplicit)
	}
}

func TestPrepareUnknownVariantAndDanglingBindingFail(t *testing.T) {
	s := newStore(t)
	if _, _, err := Prepare(s, "claude", "nope", "", nil, nil); err == nil {
		t.Error("unknown explicit variant must fail")
	}
	dir := t.TempDir()
	s.Projects[dir] = map[string]string{"claude": "gone"}
	if _, _, err := Prepare(s, "claude", "", dir, nil, nil); err == nil {
		t.Error("binding to a removed variant must fail, not fall back")
	}
}

func TestEnvDropsInheritedOAuthTokenForAClaudeProfileHome(t *testing.T) {
	base := []string{"CLAUDE_CODE_OAUTH_TOKEN=shell-account", "PATH=/bin"}
	got, err := Env(base, &variant.Variant{CLI: "claude", Name: "work", Home: "/p/work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range got {
		if kv == "CLAUDE_CODE_OAUTH_TOKEN=shell-account" {
			t.Fatalf("inherited token kept: %v", got)
		}
	}
	if base[0] != "CLAUDE_CODE_OAUTH_TOKEN=shell-account" {
		t.Error("caller's base slice was modified")
	}
	got, _ = Env(base, &variant.Variant{CLI: "claude", Name: "q", Env: []string{"A=1"}}, nil)
	if !slices.Contains(got, "CLAUDE_CODE_OAUTH_TOKEN=shell-account") {
		t.Error("a preset-only variant lost the shell token")
	}
}

// A token swrm injected into the parent session is that session's account; a launch from inside it must not inherit it.
func TestEnvDropsATokenSwrmInjectedForTheParentSession(t *testing.T) {
	base := []string{"CLAUDE_CODE_OAUTH_TOKEN=work-token", variant.TokenEnvMarker + "=CLAUDE_CODE_OAUTH_TOKEN", "PATH=/bin"}
	for _, v := range []*variant.Variant{
		{CLI: "claude", Name: "standard", IsStandard: true},
		{CLI: "claude", Name: "q", Env: []string{"A=1"}},
		nil,
	} {
		got, err := Env(base, v, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range got {
			if strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN=") || strings.HasPrefix(kv, variant.TokenEnvMarker+"=") {
				t.Errorf("%v: inherited %s", v, kv)
			}
		}
	}
	if got, _ := Env([]string{"CURSOR_API_KEY=k", variant.TokenEnvMarker + "=PATH", "PATH=/bin"}, nil, nil); !slices.Contains(got, "PATH=/bin") {
		t.Error("a marker naming an arbitrary variable stripped it")
	}
}

func TestEnvDropsAnInheritedProfileHomeForAHomelessLaunch(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	prof := filepath.Join(config.Home(), "accounts", "claude", "work")
	base := []string{"CLAUDE_CONFIG_DIR=" + prof, "CODEX_HOME=" + filepath.Join(config.Home(), "accounts", "codex", "w"),
		"XDG_DATA_HOME=" + filepath.Join(config.Home(), "accounts", "opencode", "o"), "PATH=/bin"}
	got, err := Env(base, &variant.Variant{CLI: "claude", Name: "standard", IsStandard: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("profile homes leaked into a standard launch: %v", got)
	}
	custom := []string{"CLAUDE_CONFIG_DIR=/custom/claude"}
	if got, _ := Env(custom, nil, nil); !slices.Equal(got, custom) {
		t.Errorf("custom dir outside accounts/ dropped: %v", got)
	}
}

// `variant add --home ~/claude-work` puts a profile home outside accounts/;
// inherited from a profile shell it must be dropped all the same.
func TestEnvDropsAnInheritedProfileHomeOutsideAccounts(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	prof := filepath.Join(t.TempDir(), "claude-work")
	if err := os.WriteFile(variant.StorePath(), []byte("[[variant]]\n  cli = \"claude\"\n  name = \"work\"\n  home = \""+prof+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Env([]string{"CLAUDE_CONFIG_DIR=" + prof, "PATH=/bin"}, nil, nil)
	if err != nil || !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("profile home outside accounts/ kept: %v %v", got, err)
	}
	if got, _ := Env([]string{"CODEX_HOME=" + prof}, nil, nil); len(got) != 1 {
		t.Errorf("a claude profile home counted for codex: %v", got)
	}
}

// A launch from inside an agy profile session gets the real HOME back.
func TestEnvGivesTheRealHomeBackInsideAnAgyProfile(t *testing.T) {
	base := []string{"HOME=/real/.config/swrm/accounts/antigravity/a", "SWRM_USER_HOME=/real", "PATH=/bin"}
	got, err := Env(base, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "HOME=/real") || slices.Contains(got, "SWRM_USER_HOME=/real") || slices.Contains(got, base[0]) {
		t.Fatalf("got %v", got)
	}
	if got, _ := Env([]string{"HOME=/h", "PATH=/bin"}, nil, nil); !slices.Contains(got, "HOME=/h") {
		t.Errorf("HOME changed outside a profile session: %v", got)
	}
}

func TestEnvDropsAnInheritedProfileHomeOfAnotherCLI(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	prof := filepath.Join(config.Home(), "accounts", "claude", "work")
	got, err := Env([]string{"CLAUDE_CONFIG_DIR=" + prof, "PATH=/bin"}, &variant.Variant{CLI: "opencode", Name: "o", Home: "/p/o"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(got, "CLAUDE_CONFIG_DIR="+prof) || !slices.Contains(got, "XDG_DATA_HOME=/p/o") {
		t.Fatalf("a claude profile home leaked into an opencode profile launch: %v", got)
	}
}

// A preset's provider env set for the parent session must not reach a launch of another variant or an account.
func TestEnvDropsAPresetsEnvSwrmSetForTheParentSession(t *testing.T) {
	preset := &variant.Variant{CLI: "claude", Name: "mm", Env: []string{"ANTHROPIC_BASE_URL=https://mm", "ANTHROPIC_AUTH_TOKEN=$SWRM_TEST_KEY"}}
	parent, err := Env([]string{"PATH=/bin", "USER_OWN=x", "SWRM_TEST_KEY=k"}, preset, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []*variant.Variant{nil, {CLI: "claude", Name: "standard", IsStandard: true}, {CLI: "claude", Name: "q", Env: []string{"ANTHROPIC_MODEL=q"}}} {
		got, err := Env(parent, v, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range got {
			if strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") || strings.HasPrefix(kv, "ANTHROPIC_AUTH_TOKEN=") {
				t.Errorf("%v: inherited %s", v, kv)
			}
		}
		if !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "USER_OWN=x") {
			t.Errorf("%v: dropped the user's own environment: %v", v, got)
		}
	}
	if got, _ := Env([]string{"ANTHROPIC_BASE_URL=mine", "PATH=/bin"}, nil, nil); !slices.Contains(got, "ANTHROPIC_BASE_URL=mine") {
		t.Error("a base URL the user exported, with no marker, was dropped")
	}
	if got, _ := Env([]string{variant.EnvMarker + "=PATH,HOME", "PATH=/bin", "HOME=/h"}, nil, nil); !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "HOME=/h") {
		t.Error("a marker naming PATH or HOME stripped it")
	}
}

// A $VAR in a variant's Env resolves against the launch's own environment, not the parent session's.
func TestEnvResolvesVariantReferencesAgainstTheLaunchEnv(t *testing.T) {
	t.Setenv("ZAI_API_KEY", "")
	glm := &variant.Variant{CLI: "claude", Name: "glm", Env: []string{"ANTHROPIC_AUTH_TOKEN=$ZAI_API_KEY"}}
	got, err := Env([]string{"PATH=/bin"}, glm, []string{"ZAI_API_KEY=from-flag"})
	if err != nil || !slices.Contains(got, "ANTHROPIC_AUTH_TOKEN=from-flag") {
		t.Fatalf("--env did not feed the reference: %v %v", got, err)
	}

	t.Setenv("PARENT_KEY", "parent-literal")
	parent := []string{"PATH=/bin", "PARENT_KEY=parent-literal", variant.EnvMarker + "=PARENT_KEY"}
	child := &variant.Variant{CLI: "claude", Name: "c", Env: []string{"ANTHROPIC_AUTH_TOKEN=$PARENT_KEY"}}
	if got, err := Env(parent, child, nil); err == nil {
		t.Fatalf("a parent preset's value resolved a child's reference: %v", got)
	}
}

// OpenCode 2 finds its background service under $XDG_STATE_HOME, so a
// profile gets a state home of its own, and an inherited one is dropped like
// an inherited data home.
func TestEnvGivesAnOpenCodeProfileItsOwnStateHome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	got, err := Env([]string{"PATH=/bin"}, &variant.Variant{CLI: "opencode", Name: "o", Home: "/p/o"}, nil)
	if err != nil || !slices.Contains(got, "XDG_DATA_HOME=/p/o") || !slices.Contains(got, "XDG_STATE_HOME="+filepath.Join("/p/o", "state")) {
		t.Fatalf("got %v %v", got, err)
	}
	prof := filepath.Join(config.Home(), "accounts", "opencode", "o")
	custom := filepath.Join(t.TempDir(), "oc")
	if err := os.WriteFile(variant.StorePath(), []byte("[[variant]]\n  cli = \"opencode\"\n  name = \"c\"\n  home = \""+custom+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/bin", "XDG_STATE_HOME=" + filepath.Join(prof, "state")}
	if got, _ := Env(base, nil, nil); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("an inherited profile state home under accounts/ was kept: %v", got)
	}
	base = []string{"PATH=/bin", "XDG_STATE_HOME=" + filepath.Join(custom, "state")}
	if got, _ := Env(base, nil, nil); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("an inherited state home of a listed profile was kept: %v", got)
	}
	own := []string{"XDG_STATE_HOME=/u/.local/state"}
	if got, _ := Env(own, nil, nil); !slices.Equal(got, own) {
		t.Errorf("the user's own state home was dropped: %v", got)
	}
}

// Claude Code prefers an API key or auth token to the account in
// CLAUDE_CONFIG_DIR, so one the shell exports ran claude@work on the shell's.
func TestEnvDropsShellCredentialsForAClaudeAccount(t *testing.T) {
	base := []string{"ANTHROPIC_API_KEY=shell-key", "ANTHROPIC_AUTH_TOKEN=shell-token", "PATH=/bin"}
	creds := func(env []string) string {
		var out []string
		for _, kv := range env {
			if strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") || strings.HasPrefix(kv, "ANTHROPIC_AUTH_TOKEN=") {
				out = append(out, kv)
			}
		}
		return strings.Join(out, " ")
	}
	const both = "ANTHROPIC_API_KEY=shell-key ANTHROPIC_AUTH_TOKEN=shell-token"
	std := variant.StandardBlueprint("claude")
	for _, tc := range []struct {
		name      string
		v         *variant.Variant
		overrides []string
		want      string
	}{
		{"account home", &variant.Variant{CLI: "claude", Name: "work", Home: "/p/work"}, nil, ""},
		{"its own Env sets one", &variant.Variant{CLI: "claude", Name: "work", Home: "/p/work", Env: []string{"ANTHROPIC_API_KEY=own"}}, nil, "ANTHROPIC_API_KEY=own"},
		{"its own Env takes the shell's", &variant.Variant{CLI: "claude", Name: "work", Home: "/p/work", Env: []string{"ANTHROPIC_API_KEY=$ANTHROPIC_API_KEY"}}, nil, "ANTHROPIC_API_KEY=shell-key"},
		{"--env sets one", &variant.Variant{CLI: "claude", Name: "work", Home: "/p/work"}, []string{"ANTHROPIC_AUTH_TOKEN=flag"}, "ANTHROPIC_AUTH_TOKEN=flag"},
		{"provider preset", &variant.Variant{CLI: "claude", Name: "q", Env: []string{"ANTHROPIC_BASE_URL=https://q"}}, nil, both},
		{"standard", &std, nil, both},
		{"no variant", nil, nil, both},
		{"another CLI's account", &variant.Variant{CLI: "codex", Name: "work", Home: "/p/cx"}, nil, both},
	} {
		got, err := Env(base, tc.v, tc.overrides)
		if err != nil || creds(got) != tc.want {
			t.Errorf("%s: %q (err %v), want %q", tc.name, creds(got), err, tc.want)
		}
	}
	// The token itself cannot be read here; the shell's must still not stand in for it.
	got, err := Env(base, &variant.Variant{CLI: "claude", Name: "swrm-test-no-such-token", TokenRef: "keychain:x"}, nil)
	if err == nil || creds(got) != "" {
		t.Errorf("token account: %q (err %v), want no shell credentials", creds(got), err)
	}
}

func TestEnvDropsShellRoutingForAClaudeAccount(t *testing.T) {
	var base []string
	for _, n := range AccountDropped {
		base = append(base, n+"=shell")
	}
	base = append(base, "PATH=/bin")
	got, err := Env(base, &variant.Variant{CLI: "claude", Name: "work", Home: "/p/work", Env: []string{"ANTHROPIC_BASE_URL=https://own"}}, []string{"ANTHROPIC_PROFILE=flag"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range AccountDropped {
		switch v := lookup(got, n); {
		case n == "ANTHROPIC_BASE_URL" && v != "https://own", n == "ANTHROPIC_PROFILE" && v != "flag":
			t.Errorf("%s = %q, its own value must win", n, v)
		case n != "ANTHROPIC_BASE_URL" && n != "ANTHROPIC_PROFILE" && v != "":
			t.Errorf("%s = %q survived an account launch", n, v)
		}
	}
	kept, _ := Env(base, &variant.Variant{CLI: "claude", Name: "q", Env: []string{"ANTHROPIC_BASE_URL=https://q"}}, nil)
	if lookup(kept, "CLAUDE_CODE_USE_BEDROCK") != "shell" {
		t.Error("a provider preset must keep the shell's other routing")
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

// prober answers with who is signed in under the launched CLAUDE_CONFIG_DIR.
type prober struct {
	adapter.Adapter
	asked int
	say   func(home string) (adapter.Auth, error)
}

func (p *prober) AuthStatus(_ context.Context, env []string) (adapter.Auth, error) {
	p.asked++
	home, _ := adapter.EnvValue(env, "CLAUDE_CONFIG_DIR")
	return p.say(home)
}

func TestLoginForCachesAnswersAndNeverFailures(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	fail := false
	p := &prober{say: func(home string) (adapter.Auth, error) {
		if fail {
			return adapter.Auth{}, errors.New("timed out")
		}
		return adapter.Auth{SignedIn: true, Account: home + "@example.com"}, nil
	}}
	v := &variant.Variant{CLI: "claude", Name: "work", Home: "/h"}

	l, err := LoginFor(t.Context(), p, v, false)
	if err != nil || l.Account != "/h@example.com" {
		t.Fatalf("login = %+v %v", l, err)
	}
	if _, _ = LoginFor(t.Context(), p, v, false); p.asked != 1 {
		t.Errorf("asked %d times, want the cached answer", p.asked)
	}
	if st, err := os.Stat(authFile.path()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("auth cache: %v %v", st, err)
	}

	fail = true
	l, err = LoginFor(t.Context(), p, v, true)
	if err == nil || l.Account == "" || l.SignedOut() {
		t.Errorf("a failed probe = %+v %v, want the last answer with the error", l, err)
	}
	Forget(v)
	if _, ok := CachedLogin(v); ok {
		t.Error("Forget kept the login")
	}
	l, err = LoginFor(t.Context(), p, v, false)
	if err == nil || l.Known() || l.SignedOut() {
		t.Errorf("never answered = %+v %v, want unknown", l, err)
	}
	if _, ok := CachedLogin(v); ok {
		t.Error("a failure was cached")
	}

	if _, err := LoginFor(t.Context(), p, &variant.Variant{CLI: "claude", Name: "q", Env: []string{"A=1"}}, false); !errors.Is(err, ErrProvider) {
		t.Errorf("provider: %v", err)
	}
	if _, err := LoginFor(t.Context(), nil, v, false); !errors.Is(err, adapter.ErrNotSupported) {
		t.Errorf("a CLI that cannot be asked: %v", err)
	}
}

func TestOldReadingsAreDropped(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	authFile.edit(func(m map[string]Login) {
		m["claude/old"] = Login{CheckedAt: time.Now().Add(-cacheKeep - time.Hour)}
		m["claude/new"] = Login{CheckedAt: time.Now()}
	})
	authFile.edit(func(map[string]Login) {})
	if m := authFile.load(); len(m) != 1 {
		t.Errorf("kept %v", m)
	}
}

func TestTwinsAreTheSameAccountAndOrganization(t *testing.T) {
	in := func(who, org string) Login {
		return Login{Auth: adapter.Auth{SignedIn: true, Account: who, OrgID: org}}
	}
	vs := []variant.Variant{
		{CLI: "claude", Name: "standard", IsStandard: true}, {CLI: "claude", Name: "work", Home: "/w"},
		{CLI: "claude", Name: "team", Home: "/t"}, {CLI: "claude", Name: "effort", Home: "/w", Env: []string{"X=1"}},
		{CLI: "codex", Name: "work", Home: "/c"}, {CLI: "opencode", Name: "a", Home: "/a"}, {CLI: "opencode", Name: "b", Home: "/b"},
	}
	got := Twins(vs, map[string]Login{
		"claude@standard": in("a@example.com", "o1"), "claude@work": in("a@example.com", "o1"), "claude@team": in("a@example.com", "o2"),
		"claude@effort": in("a@example.com", "o1"), "codex@work": in("a@example.com", "o1"), "opencode@a": in("", ""), "opencode@b": in("", ""),
	})
	if len(got) != 2 || strings.Join(got["claude@standard"], " ") != "work" || strings.Join(got["claude@work"], " ") != "standard" {
		t.Errorf("twins = %v", got)
	}
}

// loginAdapter opens its login in the folder it is given.
type loginAdapter struct{ adapter.Adapter }

func (loginAdapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{LoginArgs: []string{"auth", "login"}}
}

func (loginAdapter) LaunchCommand(dir string, args []string) (process.Spec, error) {
	return process.Spec{Cmd: "true", Args: args, Dir: dir}, nil
}

// Inside an agy profile session HOME is the profile's, not the user's.
func TestLoginCmdRunsInTheRealHome(t *testing.T) {
	real := t.TempDir()
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.UserHomeEnv, real)
	cmd, err := LoginCmd(loginAdapter{}, &variant.Variant{CLI: "claude", Name: "w", Home: t.TempDir()})
	if err != nil || cmd.Dir != real {
		t.Fatalf("login cmd = %+v, %v; want it run in %s", cmd, err, real)
	}
}

// CachedLogin is the last known answer, without running anything.
func CachedLogin(v *variant.Variant) (Login, bool) {
	l, ok := authFile.load()[cacheKey(v)]
	return l, ok && !v.IsPreset()
}

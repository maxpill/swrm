// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/configbundle"
	"github.com/maxpill/swrm/internal/variant"
)

// capture runs f with stdout and stderr going to files and returns both.
func capture(t *testing.T, f func() error) (stdout, stderr string, err error) {
	t.Helper()
	dir := t.TempDir()
	outPath, errPath := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	outFile, _ := os.Create(outPath)
	errFile, _ := os.Create(errPath)
	origOut, origErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	defer func() {
		os.Stdout, os.Stderr = origOut, origErr
		_ = outFile.Close()
		_ = errFile.Close()
		o, _ := os.ReadFile(outPath)
		e, _ := os.ReadFile(errPath)
		stdout, stderr = string(o), string(e)
	}()
	return "", "", f()
}

type recipeAdapter struct {
	adapter.Adapter
	id  string
	cmd string
	// version is a file holding the installed version; absent is not installed.
	version string
}

func (a recipeAdapter) Detect(context.Context) (adapter.Detection, error) {
	v, err := os.ReadFile(a.version)
	return adapter.Detection{Installed: err == nil, Version: strings.TrimSpace(string(v))}, nil
}

func (a recipeAdapter) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: a.id} }
func (a recipeAdapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{Install: &adapter.InstallSpec{InstallCmd: a.cmd, UpdateCmd: a.cmd}}
}

func useAdapters(t *testing.T, all ...adapter.Adapter) {
	t.Helper()
	before := adapter.All()
	adapter.Reset(all)
	t.Cleanup(func() { adapter.Reset(before) })
}

func TestATargetWithoutANameAfterTheAtIsRefused(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	useAdapters(t, recipeAdapter{id: "claude"})
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Add(variant.Variant{CLI: "claude", Name: "work", Home: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := vs.Switch("claude", "work"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"default", "claude@"}, {"bind", "claude@", t.TempDir()}, {"unbind", "claude@"}, {"add", "claude@", "--home", t.TempDir()},
		{"edit", "claude@", "--desc", "x"}, {"remove", "claude@"}, {"copy", "claude@work", "claude@"}, {"rename", "claude@work", "claude@"},
		{"show", "claude@"}, {"failover", "claude@", "work"}, {"login", "claude@"}, {"token", "claude@"}, {"usage", "claude@"},
	} {
		if _, _, err := capture(t, func() error { return runProfile(args) }); err == nil || !strings.Contains(err.Error(), "missing a name") {
			t.Errorf("profile %v: err = %v, want it to say a name is missing", args, err)
		}
	}
	if _, err := handoffTarget("claude@"); err == nil || !strings.Contains(err.Error(), "missing a name") {
		t.Errorf("handoff --to claude@: %v", err)
	}
	after, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := after.Find("claude", "work"); v == nil || !v.Default {
		t.Error("claude@ cleared the default")
	}

	if cli, name, err := parseTarget("claude"); cli != "claude" || name != "" || err != nil {
		t.Errorf("plain claude = %q %q %v", cli, name, err)
	}
	if _, err := handoffTarget("claude"); err != nil {
		t.Errorf("handoff --to claude: %v", err)
	}
	if _, _, err := capture(t, func() error { return runProfile([]string{"default", "claude"}) }); err != nil {
		t.Errorf("profile default claude: %v", err)
	}
	if v, _ := mustLoad(t).Find("claude", "standard"); !v.Default {
		t.Error("plain claude did not mean standard")
	}
}

func mustLoad(t *testing.T) *variant.Store {
	t.Helper()
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

// profile runs one `swrm profile` command and returns its output.
func profile(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := capture(t, func() error { return runProfile(args) })
	if err != nil {
		t.Fatalf("swrm profile %s: %v\n%s%s", strings.Join(args, " "), err, out, errOut)
	}
	return out
}

func TestProfileAddNeverChangesTheDefault(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, target := range []string{"claude@first", "codex@first", "antigravity@first"} {
		out := profile(t, "add", target)
		if !strings.Contains(out, "next: swrm profile login "+target) {
			t.Errorf("add %s does not name the next step:\n%s", target, out)
		}
	}
	for _, v := range mustLoad(t).Variants {
		if v.Default {
			t.Errorf("%s became the default", v.Target())
		}
	}
	if out := profile(t, "add", "cursor@x"); !strings.Contains(out, "next: swrm profile token cursor@x") {
		t.Errorf("cursor has no login of its own to offer:\n%s", out)
	}
	t.Setenv("SWRM_TEST_KEY", "")
	if out := profile(t, "add", "claude@glm", "--env", "ANTHROPIC_BASE_URL=https://x.io,ANTHROPIC_AUTH_TOKEN=$SWRM_TEST_KEY"); !strings.Contains(out, "$SWRM_TEST_KEY") || strings.Contains(out, "login") {
		t.Errorf("a provider with an unset key:\n%s", out)
	}
}

func TestProfileAddCurrentSaysWhatItCopied(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	if out := profile(t, "add", "antigravity@empty", "--current"); !strings.Contains(out, "nothing was imported") || !strings.Contains(out, "swrm profile login antigravity@empty") {
		t.Errorf("empty ~/.gemini:\n%s", out)
	}
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini", "oauth_creds.json"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := profile(t, "add", "antigravity@b", "--current"); !strings.Contains(out, "copied from ~/.gemini: oauth_creds.json\n") || strings.Contains(out, "user_id") || strings.Contains(out, "next:") {
		t.Errorf("import:\n%s", out)
	}
	if err := runProfile([]string{"add", "claude@x", "--current"}); err == nil || !strings.Contains(err.Error(), "cannot copy") {
		t.Errorf("claude --current: %v", err)
	}
	for _, flag := range []string{"--curent", "extra"} {
		if err := runProfile([]string{"add", "claude@x", flag}); err == nil {
			t.Errorf("%q was ignored", flag)
		}
	}
	if _, ok := mustLoad(t).Find("claude", "x"); ok {
		t.Error("a refused add created the profile")
	}
}

func TestProfileRenameBindFailoverAndRemove(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	profile(t, "add", "claude@a")
	profile(t, "add", "claude@b")
	profile(t, "bind", "claude@a", dir)
	if out := profile(t, "failover", "claude@b", "a"); !strings.Contains(out, "falls back to a") {
		t.Errorf("failover:\n%s", out)
	}
	home := mustLoad(t).Variants[0].Home
	if out := profile(t, "rename", "claude@a", "job"); !strings.Contains(out, home) {
		t.Errorf("rename does not say the home stays:\n%s", out)
	}
	vs := mustLoad(t)
	b, _ := vs.Find("claude", "b")
	if v, ok := vs.Find("claude", "job"); !ok || v.Home != home || vs.Bound("claude", dir) != "job" || len(b.Failover) != 1 || b.Failover[0] != "job" {
		t.Errorf("after the rename: %+v, bindings %v, failover %v", v, vs.Projects, b.Failover)
	}
	if err := runProfile([]string{"unbind", "claude@b", dir}); err == nil || !strings.Contains(err.Error(), "uses claude@job") {
		t.Errorf("unbinding another profile: %v", err)
	}
	profile(t, "unbind", "claude@job", dir)
	profile(t, "failover", "claude@b", "none")
	if vs := mustLoad(t); len(vs.Projects) != 0 {
		t.Errorf("bindings left: %v", vs.Projects)
	} else if b, _ := vs.Find("claude", "b"); len(b.Failover) != 0 {
		t.Errorf("failover left: %v", b.Failover)
	}
	if err := runProfile([]string{"failover", "opencode@x", "y"}); err == nil {
		t.Error("failover accepted for a profile that does not exist")
	}
	profile(t, "add", "opencode@x")
	if err := runProfile([]string{"failover", "opencode@x", "none"}); err == nil || !strings.Contains(err.Error(), "claude and codex") {
		t.Errorf("failover on a CLI that reports no plan: %v", err)
	}
	if out := profile(t, "remove", "claude@job"); !strings.Contains(out, home) {
		t.Errorf("remove does not say where the sessions are:\n%s", out)
	}
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	s.Variants = append(s.Variants, variant.Variant{CLI: "claude", Name: "tok", Home: t.TempDir(), TokenRef: "keychain:swrm-test"})
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if out := profile(t, "remove", "claude@tok"); (runtime.GOOS == "darwin") != strings.Contains(out, `still in the keychain as "swrm:claude:tok"`) {
		t.Errorf("remove with a token:\n%s", out)
	}
}

// fakeClaude signs in the home it is logged in to and reports a plan for it.
const fakeClaude = `#!/bin/sh
case "$1 $2" in
"--version ") echo "2.1.0 (Claude Code)";;
"auth login") mkdir -p "$CLAUDE_CONFIG_DIR" && echo "$FAKE_WHO" > "$CLAUDE_CONFIG_DIR/who";;
"auth status")
  if [ -f "$CLAUDE_CONFIG_DIR/who" ]; then
    echo "{\"loggedIn\":true,\"email\":\"$(cat "$CLAUDE_CONFIG_DIR/who")\",\"orgId\":\"o\",\"subscriptionType\":\"max\",\"planTier\":\"max_5x\"}"
  else
    echo '{"loggedIn":false}'; exit 1
  fi;;
"-p --no-session-persistence") echo "Current week (all models): 64% used";;
*) exit 1;;
esac
`

func withFakeClaude(t *testing.T) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(os.Getenv("HOME"), ".claude"))
	useAdapters(t, claude.New())
}

func TestProfileLoginSignsInTheProfilesHomeAndListShowsIt(t *testing.T) {
	withFakeClaude(t)
	t.Setenv("FAKE_WHO", "a@example.com")
	dir := t.TempDir()
	t.Chdir(dir)
	profile(t, "add", "claude@work")
	if out := profile(t, "list"); !strings.Contains(out, "signed out") || !strings.Contains(out, "! claude@work: signed out") {
		t.Errorf("list before the login:\n%s", out)
	}
	if out := profile(t, "login", "claude@work"); !strings.Contains(out, "claude@work is signed in: a@example.com · max 5x") {
		t.Errorf("login:\n%s", out)
	}
	profile(t, "bind", "claude@work")
	out := profile(t, "list")
	row := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, " work ") {
			row = l
		}
	}
	for _, want := range []string{"a@example.com", "max 5x", "week 64%", "this folder"} {
		if !strings.Contains(row, want) {
			t.Errorf("the row lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "!") {
		t.Errorf("a signed-in profile still warns:\n%s", out)
	}

	var got []profileJSON
	if err := json.Unmarshal([]byte(profile(t, "list", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind != "standard" || got[0].SignedIn == nil || *got[0].SignedIn || got[1].Account != "a@example.com" || len(got[1].Limits) != 1 || !got[1].Here {
		t.Errorf("json = %+v", got)
	}
	if out := profile(t, "show", "claude@work"); !strings.Contains(out, "a@example.com · max 5x") || !strings.Contains(out, "week 64%") {
		t.Errorf("show:\n%s", out)
	}

	// The same account behind a second profile adds no quota.
	profile(t, "add", "claude@twin")
	profile(t, "login", "claude@twin")
	if out := profile(t, "list"); !strings.Contains(out, "! claude@twin: same account as @work") {
		t.Errorf("two profiles on one account:\n%s", out)
	}
}

func TestProfileLoginRefusesOneThatWouldLandElsewhere(t *testing.T) {
	withFakeClaude(t)
	useAdapters(t, claude.New(), recipeAdapter{id: "cursor"})
	profile(t, "add", "cursor@x")
	profile(t, "add", "claude@glm", "--env", "ANTHROPIC_BASE_URL=https://example.com")
	for target, want := range map[string]string{"cursor@x": "swrm profile token cursor@x", "claude@glm": "is a provider"} {
		if err := runProfile([]string{"login", target}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("login %s: %v", target, err)
		}
	}
	profile(t, "add", "codex@x")
	for _, target := range []string{"codex@x", "claude"} {
		if err := runProfile([]string{"token", target}); err == nil {
			t.Errorf("token accepted for %s", target)
		}
	}
}

func TestProfileRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	for _, args := range [][]string{
		{"switch", "claude@x"}, {"show", "gemini@x"}, {"show", "claude@gone"}, {"rename", "claude@gone"}, {"edit", "claude@standard", "--desc", "x"},
		{"rename", "claude@standard", "y"}, {"remove", "claude@standard"}, {"add", "claude"}, {"list", "--jsn"}, {"rotate"}, {"rotate", "claude"},
	} {
		if _, _, err := capture(t, func() error { return runProfile(args) }); err == nil {
			t.Errorf("swrm profile %v succeeded", args)
		}
	}
}

func TestProfileShowRedactsLiteralSecrets(t *testing.T) {
	withFakeClaude(t)
	profile(t, "add", "claude@qwen", "--env", "ANTHROPIC_AUTH_TOKEN=sk-literal,ANTHROPIC_BASE_URL=https://x.io")
	out := profile(t, "show", "claude@qwen")
	if strings.Contains(out, "sk-literal") || !strings.Contains(out, "ANTHROPIC_AUTH_TOKEN=<redacted>") || !strings.Contains(out, "ANTHROPIC_BASE_URL=https://x.io") {
		t.Errorf("show printed:\n%s", out)
	}
	if out := profile(t, "list", "--json"); strings.Contains(out, "sk-literal") {
		t.Errorf("list --json printed:\n%s", out)
	}
}

// `profile default` on antigravity copies the profile's credentials into ~/.gemini.
func TestProfileDefaultSyncsAntigravityCredentials(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	prof := filepath.Join(t.TempDir(), "agy")
	if err := os.MkdirAll(filepath.Join(prof, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prof, ".gemini", "oauth_creds.json"), []byte("profile"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runProfile([]string{"add", "antigravity@x", "--home", prof}); err != nil {
		t.Fatal(err)
	}
	if err := runProfile([]string{"default", "antigravity@x"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".gemini", "oauth_creds.json")); string(b) != "profile" {
		t.Fatalf("~/.gemini credentials = %q, want the profile's", b)
	}
	if err := runProfile([]string{"default", "antigravity@standard"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "oauth_creds.json")); !os.IsNotExist(err) {
		t.Fatalf("standard did not restore the original ~/.gemini: %v", err)
	}
}

func TestMaskEnvNeverPrintsAResolvedReference(t *testing.T) {
	for in, want := range map[string]string{
		"ANTHROPIC_AUTH_TOKEN=$QWEN_KEY":  "ANTHROPIC_AUTH_TOKEN=$QWEN_KEY",
		"DB_PASSWORD=hunter22":            "DB_PASSWORD=<redacted>",
		"ANTHROPIC_BASE_URL=https://x.io": "ANTHROPIC_BASE_URL=https://x.io",
		"OPENAI_API_KEY=sk-literal":       "OPENAI_API_KEY=<redacted>",
		"OPENAI_APIKEY=abc123def":         "OPENAI_APIKEY=<redacted>",
		"GITHUB_PAT=ghx123":               "GITHUB_PAT=<redacted>",
		"PROXY_URL=https://u:p@x.io":      "PROXY_URL=<redacted>",
		"ANTHROPIC_MODEL=glm-5":           "ANTHROPIC_MODEL=glm-5",
		"API_TIMEOUT_MS=3000000":          "API_TIMEOUT_MS=3000000",
	} {
		if got := configbundle.MaskEnv(in); got != want {
			t.Errorf("MaskEnv(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProfileFailoverTrimsSpacesAroundNames(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, n := range []string{"a", "b", "c"} {
		profile(t, "add", "claude@"+n)
	}
	profile(t, "failover", "claude@b", "a, c")
	if b, _ := mustLoad(t).Find("claude", "b"); len(b.Failover) != 2 || b.Failover[0] != "a" || b.Failover[1] != "c" {
		t.Fatalf("failover = %q, want [a c]", b.Failover)
	}
	profile(t, "failover", "claude@b", " none ")
	if b, _ := mustLoad(t).Find("claude", "b"); len(b.Failover) != 0 {
		t.Errorf("failover left after none: %q", b.Failover)
	}
}

// On Linux the token is a file in the profile's home, not a keychain item.
func TestTokenStorageNamesWhereTheTokenGoes(t *testing.T) {
	if got := tokenStorage("darwin", "/h/work"); !strings.Contains(got, "keychain") {
		t.Errorf("darwin: %q", got)
	}
	got := tokenStorage("linux", "/h/work")
	if !strings.Contains(got, filepath.Join("/h/work", ".swrm-token")) || !strings.Contains(got, "0600") || strings.Contains(got, "keychain") {
		t.Errorf("linux: %q", got)
	}
}

// signal.Ignore sets SIG_IGN, which survives exec: a vendor login with no
// handler of its own (one waiting on a browser) could not be stopped by ctrl+c.
func TestProfileLoginLeavesCtrlCToTheLogin(t *testing.T) {
	withFakeClaude(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(self, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	probe := filepath.Join(t.TempDir(), "sigint")
	t.Setenv("SWRM_TEST_SIGINT_PROBE", probe)
	profile(t, "add", "claude@work")
	_, _, _ = capture(t, func() error { return runProfile([]string{"login", "claude@work"}) })
	got, err := os.ReadFile(probe)
	if err != nil {
		t.Fatalf("the login never ran: %v", err)
	}
	if string(got) != "default" {
		t.Errorf("the login started with SIGINT %s", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func addAll(t *testing.T, s *Store, vs ...Variant) {
	t.Helper()
	for _, v := range vs {
		if _, err := s.Add(v); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRenameFollowsEveryReferenceAndKeepsTheHome(t *testing.T) {
	testHome(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a"}, Variant{CLI: "claude", Name: "b"}, Variant{CLI: "codex", Name: "a"})
	dir := t.TempDir()
	for _, err := range []error{
		s.Bind(dir, "claude", "a"), s.Bind(dir, "codex", "a"),
		s.SetFailover("claude", "b", []string{"a"}), s.SetDefault("claude", "a"),
		s.Rename("claude", "a", "work"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, _ := Load()
	v, ok := got.Find("claude", "work")
	if !ok || !v.Default || v.Home != DefaultHome("claude", "a") {
		t.Fatalf("renamed = %+v, want the default with its old home", v)
	}
	if _, ok := got.Find("claude", "a"); ok {
		t.Error("the old name still resolves")
	}
	if !slices.Equal(got.BoundDirs("claude", "work"), got.BoundDirs("codex", "a")) || len(got.BoundDirs("claude", "work")) != 1 {
		t.Errorf("bindings = %v", got.Projects)
	}
	if b, _ := got.Find("claude", "b"); !slices.Equal(b.Failover, []string{"work"}) {
		t.Errorf("failover = %v", b.Failover)
	}
	for _, bad := range [][2]string{{"work", "b"}, {"work", "x y"}, {"work", "standard"}, {"standard", "x"}, {"gone", "x"}} {
		if err := got.Rename("claude", bad[0], bad[1]); err == nil {
			t.Errorf("rename %s → %s accepted", bad[0], bad[1])
		}
	}
}

// After a rename the old name is free, and its default home is still in use.
func TestAddRefusesAnotherProfilesHome(t *testing.T) {
	testHome(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a"})
	if err := s.Rename("claude", "a", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Variant{CLI: "claude", Name: "a"}); err == nil || !strings.Contains(err.Error(), "claude@work") {
		t.Fatalf("a second profile took claude@work's home and login: %v", err)
	}
	home := DefaultHome("claude", "a")
	addAll(t, s,
		Variant{CLI: "claude", Name: "work-opus", Home: home, Env: []string{"ANTHROPIC_MODEL=opus"}},
		Variant{CLI: "codex", Name: "other", Home: home},
		Variant{CLI: "claude", Name: "b"})
	if err := s.Edit("claude", "b", Variant{Home: home}); err == nil {
		t.Error("edit moved b into claude@work's home")
	}
}

func TestUnbindDropsOnlyTheFoldersOwnBinding(t *testing.T) {
	testHome(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a"}, Variant{CLI: "codex", Name: "c"})
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	_ = os.Mkdir(sub, 0o755)
	_ = s.Bind(dir, "claude", "a")
	_ = s.Bind(dir, "codex", "c")
	if _, err := s.Unbind(sub, "claude", ""); err == nil {
		t.Error("unbind in a subfolder dropped the parent's binding")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if name, err := s.Unbind(link, "claude", "a"); err != nil || name != "a" {
		t.Fatalf("unbind through a symlink = %q, %v", name, err)
	}
	got, _ := Load()
	if got.Bound("claude", dir) != "" || got.Bound("codex", dir) != "c" {
		t.Errorf("bindings = %v", got.Projects)
	}
}

func TestSetFailoverValidatesAndClears(t *testing.T) {
	testHome(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a"}, Variant{CLI: "claude", Name: "b"})
	for _, bad := range [][]string{{"gone"}, {"a"}, {"b", "b"}, {"standard"}} {
		if err := s.SetFailover("claude", "a", bad); err == nil {
			t.Errorf("failover %v accepted", bad)
		}
	}
	if err := s.SetFailover("claude", "a", []string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFailover("claude", "a", nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Find("claude", "a"); len(v.Failover) != 0 {
		t.Errorf("failover = %v, want none", v.Failover)
	}
}

func TestRotateSkipsPresetsAndIncludesStandard(t *testing.T) {
	testHome(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a-preset", Env: []string{"ANTHROPIC_BASE_URL=https://x"}})
	if _, err := s.Rotate("claude"); err == nil {
		t.Error("rotated with a single login")
	}
	addAll(t, s, Variant{CLI: "claude", Name: "solo"})
	for _, want := range []string{"solo", "standard", "solo"} {
		next, err := s.Rotate("claude")
		if err != nil || next.Name != want {
			t.Fatalf("rotate = %+v, %v, want %s", next, err, want)
		}
	}
}

// argv is readable by every local process; the token goes on stdin.
func TestKeychainAddKeepsTheTokenOutOfArgv(t *testing.T) {
	args, input, err := keychainAddCommand("swrm-claude-work", "max", "sk-ant-oat01-AbC_d.e-f")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(args, " "), "sk-ant") {
		t.Errorf("token in argv: %q", args)
	}
	if !strings.Contains(input, `-w "sk-ant-oat01-AbC_d.e-f"`) {
		t.Errorf("token missing from stdin: %q", input)
	}
	for _, bad := range []string{`a"b`, "a\\b", "a\nb"} {
		if _, _, err := keychainAddCommand("s", "u", bad); err == nil {
			t.Errorf("token %q would break out of the quoted argument", bad)
		}
	}
}

func TestStoreTokenRefusesFileTokenWithoutHome(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("keychain path")
	}
	if _, err := storeToken("cursor", "x", "", "tok"); err == nil {
		t.Fatal("token written with no home")
	}
}

// A cursor profile has no home variable, so it waits for its token.
func TestAddCursorCreatesNoHome(t *testing.T) {
	testHome(t)
	s, _ := Load()
	v, err := s.Add(Variant{CLI: "cursor", Name: "x"})
	if err != nil || v.Home != "" || !v.IsNoOp() {
		t.Fatalf("add = %+v, %v", v, err)
	}
}

// Restoring ~/.gemini runs under the lock, so a concurrent switch cannot overwrite it.
func TestRemoveRestoresGlobalCredentialsUnderTheLock(t *testing.T) {
	home := testHome(t)
	s, _ := Load()
	v, err := s.Add(Variant{CLI: "antigravity", Name: "p"})
	if err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, ".gemini", "oauth_creds.json")
	for path, body := range map[string]string{global: "original", filepath.Join(v.Home, ".gemini", "oauth_creds.json"): "profile"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Switch("antigravity", "p"); err != nil {
		t.Fatal(err)
	}
	removed := make(chan error, 1)
	if err := Locked(func() error {
		go func() { removed <- s.Remove("antigravity", "p") }()
		time.Sleep(100 * time.Millisecond)
		if b, _ := os.ReadFile(global); string(b) != "profile" {
			t.Errorf("~/.gemini = %q while another process holds the lock", b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(global); string(b) != "original" {
		t.Errorf("~/.gemini after the removal = %q, want original", b)
	}
}

// Switch reads the variant under the lock: switching to one another process
// removed must fail before ~/.gemini holds its credentials.
func TestSwitchToARemovedAntigravityVariantLeavesCredentialsAlone(t *testing.T) {
	dir := testHome(t)
	gemini := filepath.Join(dir, ".gemini")
	if err := os.MkdirAll(gemini, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gemini, "oauth_creds.json"), []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(dir, "a")
	if err := os.MkdirAll(filepath.Join(a, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a, ".gemini", "oauth_creds.json"), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "antigravity", Name: "a", Home: a}); err != nil {
		t.Fatal(err)
	}
	other, _ := Load()
	if err := other.Remove("antigravity", "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "a"); err == nil {
		t.Fatal("switched to a removed variant")
	}
	if got, _ := os.ReadFile(filepath.Join(gemini, "oauth_creds.json")); string(got) != "orig" {
		t.Errorf("credentials of a removed variant were copied: %q", got)
	}
}

// Rotate steps from the default on disk, not from a stale in-memory copy.
func TestRotateStepsFromTheCurrentDefault(t *testing.T) {
	testHome(t)
	s, _ := Load()
	for _, n := range []string{"a", "b", "c"} {
		if _, err := s.Add(Variant{CLI: "codex", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	other, _ := Load()
	if err := other.SetDefault("codex", "b"); err != nil {
		t.Fatal(err)
	}
	next, err := s.Rotate("codex")
	if err != nil {
		t.Fatal(err)
	}
	if next.Name != "c" {
		t.Errorf("rotated to %s, want c (after b, the default on disk)", next.Name)
	}
}

func TestBindReplacesAnotherPathToTheSameFolder(t *testing.T) {
	testHome(t)
	s, _ := Load()
	addAll(t, s, Variant{CLI: "claude", Name: "a"}, Variant{CLI: "claude", Name: "b"}, Variant{CLI: "codex", Name: "c"})
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ dir, cli, name string }{{real, "claude", "a"}, {real, "codex", "c"}, {link, "claude", "b"}} {
		if err := s.Bind(step.dir, step.cli, step.name); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := Load()
	n := 0
	for _, byCLI := range got.Projects {
		if _, ok := byCLI["claude"]; ok {
			n++
		}
	}
	if n != 1 || got.Bound("claude", real) != "b" || got.Bound("codex", real) != "c" {
		t.Errorf("bindings = %v, want one claude binding (b) and codex kept", got.Projects)
	}
}

func TestBoundTieBreakIsDeterministic(t *testing.T) {
	testHome(t)
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	s := &Store{Projects: map[string]map[string]string{real: {"claude": "x"}, link: {"claude": "y"}}}
	want := "x"
	if link < real {
		want = "y"
	}
	for range 100 {
		if got := s.Bound("claude", real); got != want {
			t.Fatalf("Bound = %q, want %q every time", got, want)
		}
	}
}

func TestSharedHomeAllowedWhenTheExistingProfileHasAnEnv(t *testing.T) {
	testHome(t)
	s, _ := Load()
	home := t.TempDir()
	addAll(t, s, Variant{CLI: "claude", Name: "a", Home: home, Env: []string{"X=1"}})
	if _, err := s.Add(Variant{CLI: "claude", Name: "b", Home: home}); err != nil {
		t.Errorf("a second profile on a home whose owner has an env: %v", err)
	}
}

func TestCopyOfStandardKeepsADescriptionTheUserTyped(t *testing.T) {
	testHome(t)
	s, _ := Load()
	std := StandardBlueprint("claude")
	std.Description = "my work login"
	c, err := s.Copy("claude", "standard", "work", std)
	if err != nil || c.Description != "my work login" {
		t.Fatalf("copy = %+v, %v", c, err)
	}
	std = StandardBlueprint("claude")
	if c, err = s.Copy("claude", "standard", "plain", std); err != nil || c.Description != "" {
		t.Errorf("the standard's own description was copied: %+v, %v", c, err)
	}
}

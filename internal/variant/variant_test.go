// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/maxpill/swrm/internal/config"
)

func TestStoreCRUDAndCopy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SWRM_HOME", dir)

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}

	// Initial load should contain standard blueprints
	all := s.AllWithStandards()
	if len(all) != len(SupportedCLIs) {
		t.Fatalf("initial all with standards = %d, want %d", len(all), len(SupportedCLIs))
	}

	// Add custom variant
	v, err := s.Add(Variant{
		CLI:         "claude",
		Name:        "minimax",
		Description: "MiniMax provider",
		Env:         []string{"ANTHROPIC_BASE_URL=https://api.minimaxi.chat/v1", "ANTHROPIC_AUTH_TOKEN=$MINIMAX_API_KEY"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "minimax" {
		t.Errorf("added variant name = %q, want minimax", v.Name)
	}

	// Find custom variant
	found, ok := s.Find("claude", "minimax")
	if !ok || found.Description != "MiniMax provider" {
		t.Fatalf("Find(claude, minimax) = %+v, %v", found, ok)
	}

	// Copy from custom variant
	copied, err := s.Copy("claude", "minimax", "minimax-fast", *found)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Name != "minimax-fast" {
		t.Errorf("copied name = %q, want minimax-fast", copied.Name)
	}

	// Standard blueprint is not editable or removable
	if err := s.Edit("claude", "standard", Variant{Name: "modified"}); err == nil {
		t.Error("expected error editing standard blueprint")
	}
	if err := s.Remove("claude", "standard"); err == nil {
		t.Error("expected error removing standard blueprint")
	}

	// Copy from standard blueprint
	std, ok := s.Find("claude", "standard")
	if !ok {
		t.Fatal("no standard blueprint found")
	}
	customStd, err := s.Copy("claude", "standard", "custom-claude", *std)
	if err != nil {
		t.Fatal(err)
	}
	if customStd.Name != "custom-claude" || customStd.IsStandard {
		t.Errorf("copied standard variant = %+v", customStd)
	}

	// Remove custom variant
	if err := s.Remove("claude", "minimax-fast"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Find("claude", "minimax-fast"); ok {
		t.Error("minimax-fast still found after remove")
	}
}

func TestResolveEnvWithShellExpansion(t *testing.T) {
	v := &Variant{
		CLI:  "claude",
		Name: "test-var",
		Env:  []string{"API_KEY=$TEST_SECRET", "PLAIN=static_value", "BRACED=${TEST_SECRET}"},
	}
	getenv := func(k string) string {
		if k == "TEST_SECRET" {
			return "supersecret123"
		}
		return ""
	}
	env, err := ResolveEnv(v, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 4 || env[3] != EnvMarker+"=API_KEY,PLAIN,BRACED" {
		t.Fatalf("resolved env = %v, want 3 values and the marker naming them", env)
	}
	if env[0] != "API_KEY=supersecret123" || env[1] != "PLAIN=static_value" || env[2] != "BRACED=supersecret123" {
		t.Errorf("unexpected resolved env: %v", env)
	}

	// Missing env variable in shell returns error
	vMissing := &Variant{
		CLI:  "claude",
		Name: "test-missing",
		Env:  []string{"API_KEY=$UNSET_VAR"},
	}
	if _, err := ResolveEnv(vMissing, getenv); err == nil {
		t.Error("expected error for unset shell variable")
	}
}

func TestDeletionSticksAcrossLoads(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SWRM_HOME", dir)

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Variant{CLI: "claude", Name: "minimax", Env: []string{"KEY=value"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("claude", "minimax"); err != nil {
		t.Fatal(err)
	}
	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Find("claude", "minimax"); ok {
		t.Error("variant reappeared after deletion on a subsequent Load")
	}
}

func testHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SWRM_HOME", filepath.Join(dir, "swrm"))
	t.Setenv("HOME", dir)
	return dir
}

func TestLegacyFilesMigrateOnce(t *testing.T) {
	testHome(t)
	_ = os.MkdirAll(config.Home(), 0o755)
	accounts := filepath.Join(config.Home(), "accounts.toml")
	presets := filepath.Join(config.Home(), "presets.toml")
	_ = os.WriteFile(accounts, []byte("[[profile]]\ncli = \"antigravity\"\nname = \"work\"\nhome = \"/tmp/work\"\ndefault = true\nnote = \"main\"\n"), 0o600)
	_ = os.WriteFile(presets, []byte("[[preset]]\nname = \"qwen\"\ndescription = \"Qwen\"\nenv = [\"ANTHROPIC_BASE_URL=https://x\"]\n"), 0o600)

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Find("antigravity", "work"); !ok || v.Home != "/tmp/work" || !v.Default || v.Description != "main" {
		t.Fatalf("account not migrated: %+v %v", v, ok)
	}
	if v, ok := s.Find("claude", "qwen"); !ok || len(v.Env) != 1 || v.Description != "Qwen" {
		t.Fatalf("preset not migrated: %+v %v", v, ok)
	}
	if err := s.Remove("claude", "qwen"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{accounts, presets} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still present after migration", p)
		}
		if _, err := os.Stat(p + ".migrated"); err != nil {
			t.Errorf("%s.migrated missing: %v", p, err)
		}
	}
	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Find("claude", "qwen"); ok {
		t.Error("migrated variant came back after removal")
	}
}

func TestSetDefaultRejectsUnknown(t *testing.T) {
	testHome(t)
	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "claude", Name: "a", Default: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefault("claude", "typo"); err == nil {
		t.Fatal("SetDefault accepted an unknown variant")
	}
	if v, _ := s.Find("claude", "a"); !v.Default {
		t.Error("failed SetDefault cleared the existing default")
	}
	if err := s.SetDefault("nope", "standard"); err == nil {
		t.Error("SetDefault accepted an unsupported CLI")
	}
	if _, err := s.Rotate("nope"); err == nil {
		t.Error("Rotate accepted an unsupported CLI")
	}
}

func TestAddValidates(t *testing.T) {
	dir := testHome(t)
	s, _ := Load()
	for _, name := range []string{"a@b", "a/b", `a\b`, "a:b", "a b"} {
		if _, err := s.Add(Variant{CLI: "claude", Name: name}); err == nil {
			t.Errorf("Add accepted name %q", name)
		}
	}
	if _, err := s.Add(Variant{CLI: "claude", Name: "x", Env: []string{"NOEQUALS"}}); err == nil {
		t.Error("Add accepted env without =")
	}
	if _, err := s.Add(Variant{CLI: "claude", Name: "y", Env: []string{"1BAD=v"}}); err == nil {
		t.Error("Add accepted an invalid env name")
	}
	v, err := s.Add(Variant{CLI: "codex", Name: "h", Home: "~/profiles/h"})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "profiles", "h"); v.Home != want {
		t.Errorf("home = %q, want %q", v.Home, want)
	}
	if err := s.Edit("codex", "h", Variant{Home: "~/profiles/h2"}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, "profiles", "h2")); err != nil || !st.IsDir() {
		t.Errorf("Edit did not create the new home: %v", err)
	}
}

func TestParseEnvList(t *testing.T) {
	got, err := ParseEnvList(" A=1 , B=$X ,")
	if err != nil || !slices.Equal(got, []string{"A=1", "B=$X"}) {
		t.Fatalf("ParseEnvList = %v, %v", got, err)
	}
	if _, err := ParseEnvList("A"); err == nil {
		t.Error("ParseEnvList accepted A")
	}
}

func TestCopyDropsIdentityFields(t *testing.T) {
	testHome(t)
	s, _ := Load()
	std, _ := s.Find("antigravity", "standard")
	c, err := s.Copy("antigravity", "standard", "c1", *std)
	if err != nil {
		t.Fatal(err)
	}
	if c.Description != "" {
		t.Errorf("blueprint description copied: %q", c.Description)
	}
	src, _ := s.Add(Variant{CLI: "claude", Name: "tok", TokenRef: "keychain:swrm:claude:tok", Description: "keep"})
	c2, err := s.Copy("claude", "tok", "tok2", *src)
	if err != nil {
		t.Fatal(err)
	}
	if c2.TokenRef != "" || c2.Description != "keep" {
		t.Errorf("copy = %+v", c2)
	}
}

func TestAntigravitySwitchBacksUpAndRestoresGlobal(t *testing.T) {
	dir := testHome(t)
	global := filepath.Join(dir, ".gemini", "oauth_creds.json")
	_ = os.MkdirAll(filepath.Dir(global), 0o700)
	_ = os.WriteFile(global, []byte("original"), 0o600)

	prof := filepath.Join(dir, "prof")
	_ = os.MkdirAll(filepath.Join(prof, ".gemini"), 0o700)
	_ = os.WriteFile(filepath.Join(prof, ".gemini", "oauth_creds.json"), []byte("profile"), 0o600)

	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "antigravity", Name: "p", Home: prof}); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "p"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(global); string(b) != "profile" {
		t.Fatalf("global after switch = %q", b)
	}
	if err := s.Switch("antigravity", "p"); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "standard"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(global); string(b) != "original" {
		t.Fatalf("global after switching back to standard = %q, want original", b)
	}
}

// A variant's home is accounts/<cli>/<name>; "." or ".." would be the shared
// accounts dir or its parent, not an isolated profile.
func TestValidateNameRejectsDotNames(t *testing.T) {
	for _, bad := range []string{".", ".."} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// Two swrm processes starting together both see the legacy files; the one
// that loses the rename must not fail its launch.
func TestConcurrentLoadsMigrateWithoutError(t *testing.T) {
	testHome(t)
	_ = os.MkdirAll(config.Home(), 0o755)
	_ = os.WriteFile(filepath.Join(config.Home(), "presets.toml"), []byte("[[preset]]\nname = \"qwen\"\nenv = [\"A=b\"]\n"), 0o600)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Load(); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestConcurrentAddsBothSurvive(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	a, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, c := range []struct {
		s    *Store
		name string
	}{{a, "one"}, {b, "two"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.s.Add(Variant{CLI: "claude", Name: c.name}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"one", "two"} {
		if _, ok := got.Find("claude", n); !ok {
			t.Errorf("variant %s lost", n)
		}
	}
}

func TestUpdateRunsOnFreshStore(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	stale, _ := Load()
	if err := Update(func(s *Store) error {
		_, err := s.add(Variant{CLI: "claude", Name: "first"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := stale.SetDefault("claude", "standard"); err != nil {
		t.Fatal(err)
	}
	got, _ := Load()
	if _, ok := got.Find("claude", "first"); !ok {
		t.Error("variant added by Update lost to a stale store's write")
	}
}

func TestSyncHomesListsOnlyClaudeAndCodexHomes(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	for _, v := range []Variant{
		{CLI: "claude", Name: "work", Home: filepath.Join(home, "c")},
		{CLI: "codex", Name: "work", Home: filepath.Join(home, "x")},
		{CLI: "opencode", Name: "work", Home: filepath.Join(home, "o")},
		{CLI: "antigravity", Name: "work", Home: filepath.Join(home, "a")},
		{CLI: "claude", Name: "glm", Env: []string{"A=b"}},
	} {
		if _, err := s.Add(v); err != nil {
			t.Fatal(err)
		}
	}
	got, err := SyncHomes()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CLI != "claude" || got[1].CLI != "codex" {
		t.Fatalf("SyncHomes = %+v", got)
	}
}

func TestParseEnvListKeepsCommasInsideAValue(t *testing.T) {
	got, err := ParseEnvList("NO_PROXY=a.com,b.com, K=$X,OPTS=x,y")
	if err != nil || !slices.Equal(got, []string{"NO_PROXY=a.com,b.com", "K=$X", "OPTS=x,y"}) {
		t.Fatalf("ParseEnvList = %v, %v", got, err)
	}
}

// A failed credential copy must leave the default where ~/.gemini still is.
func TestSwitchKeepsDefaultWhenCredentialCopyFails(t *testing.T) {
	home := testHome(t)
	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "antigravity", Name: "work", Home: filepath.Join(home, "work")}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "work"); err == nil {
		t.Fatal("switch succeeded with ~/.gemini unwritable")
	}
	fresh, _ := Load()
	if v, _ := fresh.Find("antigravity", "work"); v.Default {
		t.Error("default moved to work although its credentials never arrived")
	}
}

// An edit form holds a copy read before the lock; saving it must not revert
// a default or failover another process set in between.
func TestEditKeepsFieldsItDoesNotEdit(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "claude", Name: "work", Env: []string{"A=1"}}); err != nil {
		t.Fatal(err)
	}
	form, _ := s.Find("claude", "work")
	edited := *form
	edited.Description = "renamed"

	other, _ := Load()
	if err := other.SetDefault("claude", "work"); err != nil {
		t.Fatal(err)
	}
	if err := s.Edit("claude", "work", edited); err != nil {
		t.Fatal(err)
	}
	got, _ := Load()
	v, _ := got.Find("claude", "work")
	if !v.Default || v.Description != "renamed" {
		t.Errorf("after edit: default=%v desc=%q; the concurrent default was reverted", v.Default, v.Description)
	}
}

func TestBindWithoutANameBindsStandard(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := Load()
	dir := t.TempDir()
	if err := s.Bind(dir, "claude", ""); err != nil {
		t.Fatal(err)
	}
	got, _ := Load()
	abs, _ := filepath.Abs(dir)
	if name := got.Projects[abs]["claude"]; name != "standard" {
		t.Errorf("binding = %q, want standard", name)
	}
}

func TestCopyIsolatesHomeAndSeedsClaudeSettings(t *testing.T) {
	home := testHome(t)
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{
		"cleanupPeriodDays": 36500,
		"attribution": {"commit": "", "pr": ""},
		"env": {"DO_NOT_TRACK": "1", "SECRET_API_KEY": "skip-me"},
		"providers": {"qwen": {"apiKey": "secret"}},
		"hooks": {"PreToolUse": []}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s, _ := Load()
	origHome := DefaultHome("claude", "orig")
	orig, err := s.Add(Variant{CLI: "claude", Name: "orig", Home: origHome})
	if err != nil {
		t.Fatal(err)
	}
	copied, err := s.Copy("claude", "orig", "clone", *orig)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Home == orig.Home || copied.Home != DefaultHome("claude", "clone") {
		t.Errorf("copied Home = %q, want isolated %q (not %q)", copied.Home, DefaultHome("claude", "clone"), orig.Home)
	}
	seeded, err := os.ReadFile(filepath.Join(orig.Home, "settings.json"))
	if err != nil {
		t.Fatalf("seeded settings missing: %v", err)
	}
	text := string(seeded)
	if !strings.Contains(text, "36500") {
		t.Errorf("expected cleanupPeriodDays seeded, got:\n%s", text)
	}
	if strings.Contains(text, "\"env\"") || strings.Contains(text, "SECRET_API_KEY") || strings.Contains(text, "providers") || strings.Contains(text, "hooks") {
		t.Errorf("secrets, providers, or hooks leaked into seeded settings:\n%s", text)
	}
}

// Load runs unlocked from many places (doctor among them), so it must not
// write variants.toml or rename the legacy files; the next locked update does.
func TestLoadFoldsLegacyWithoutWriting(t *testing.T) {
	testHome(t)
	_ = os.MkdirAll(config.Home(), 0o755)
	presets := filepath.Join(config.Home(), "presets.toml")
	_ = os.WriteFile(presets, []byte("[[preset]]\nname = \"qwen\"\nenv = [\"A=b\"]\n"), 0o600)

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Find("claude", "qwen"); !ok {
		t.Fatal("legacy preset not folded in")
	}
	if _, err := os.Stat(presets); err != nil {
		t.Errorf("Load renamed the legacy file: %v", err)
	}
	if _, err := os.Stat(StorePath()); !os.IsNotExist(err) {
		t.Errorf("Load wrote %s", StorePath())
	}
	if err := Update(func(*Store) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(presets + ".migrated"); err != nil {
		t.Errorf("update did not rename the legacy file: %v", err)
	}
	again, _ := Load()
	if _, ok := again.Find("claude", "qwen"); !ok {
		t.Error("migrated preset not persisted")
	}
}

func TestLoadExpandsTildeHome(t *testing.T) {
	dir := testHome(t)
	_ = os.MkdirAll(config.Home(), 0o755)
	_ = os.WriteFile(StorePath(), []byte("[[variant]]\ncli = \"codex\"\nname = \"w\"\nhome = \"~/w\"\n"), 0o600)
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Find("codex", "w"); v == nil || v.Home != filepath.Join(dir, "w") {
		t.Errorf("home = %+v, want %s", v, filepath.Join(dir, "w"))
	}
}

func TestCopyGivesCursorItsOwnHome(t *testing.T) {
	testHome(t)
	s, _ := Load()
	src, err := s.Add(Variant{CLI: "cursor", Name: "a", Home: filepath.Join(config.Home(), "accounts", "cursor", "a")})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Copy("cursor", "a", "b", *src)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(config.Home(), "accounts", "cursor", "b"); c.Home != want {
		t.Errorf("copy home = %q, want %q", c.Home, want)
	}
}

func TestRemoveActiveAntigravityRestoresGlobal(t *testing.T) {
	dir := testHome(t)
	global := filepath.Join(dir, ".gemini", "oauth_creds.json")
	_ = os.MkdirAll(filepath.Dir(global), 0o700)
	_ = os.WriteFile(global, []byte("original"), 0o600)
	prof := filepath.Join(dir, "prof")
	_ = os.MkdirAll(filepath.Join(prof, ".gemini"), 0o700)
	_ = os.WriteFile(filepath.Join(prof, ".gemini", "oauth_creds.json"), []byte("profile"), 0o600)

	s, _ := Load()
	if _, err := s.Add(Variant{CLI: "antigravity", Name: "p", Home: prof}); err != nil {
		t.Fatal(err)
	}
	if err := s.Switch("antigravity", "p"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("antigravity", "p"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(global); string(b) != "original" {
		t.Errorf("global after removing the active profile = %q, want original", b)
	}
}

func TestFindAnyRefusesAmbiguousName(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := Load()
	_, _ = s.Add(Variant{CLI: "claude", Name: "work", Env: []string{"A=1"}})
	if v, ok, err := s.FindAny("work"); err != nil || !ok || v.CLI != "claude" {
		t.Fatalf("unique FindAny = %+v %v %v", v, ok, err)
	}
	_, _ = s.Add(Variant{CLI: "codex", Name: "work", Env: []string{"A=1"}})
	if _, _, err := s.FindAny("work"); err == nil || !strings.Contains(err.Error(), "claude@work") || !strings.Contains(err.Error(), "codex@work") {
		t.Errorf("ambiguous FindAny err = %v", err)
	}
	if _, ok, err := s.FindAny("nope"); ok || err != nil {
		t.Errorf("missing FindAny = %v %v", ok, err)
	}
}

func TestEditNeedsHomeEnvOrTokenOnlyWhenThoseChange(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := Load()
	_, _ = s.Add(Variant{CLI: "cursor", Name: "bare"})
	_, _ = s.Add(Variant{CLI: "claude", Name: "env", Env: []string{"A=1"}})
	if err := s.Edit("cursor", "bare", Variant{Description: "just a label"}); err != nil {
		t.Errorf("description-only edit refused: %v", err)
	}
	if err := s.Edit("claude", "env", Variant{}); err == nil {
		t.Error("edit clearing the only env was accepted")
	}
}

// Seeded from inside another profile's session, a profile still copies the
// primary home's settings, not that profile's.
func TestSeedReadsTheRealClaudeSettingsAndSkipsEnv(t *testing.T) {
	home := testHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"theme":"real","autoMemoryDirectory":"~/.claude/memory-global","env":{"ANTHROPIC_BASE_URL":"https://x"}}`), 0o600)
	other := filepath.Join(config.Home(), "accounts", "claude", "other")
	_ = os.MkdirAll(other, 0o700)
	_ = os.WriteFile(filepath.Join(other, "settings.json"), []byte(`{"theme":"other"}`), 0o600)
	t.Setenv("CLAUDE_CONFIG_DIR", other)

	prof := filepath.Join(home, "prof")
	_ = os.MkdirAll(prof, 0o700)
	if err := SeedClaudeProfileSettings(prof); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(prof, "settings.json"))
	if !strings.Contains(string(b), "real") || !strings.Contains(string(b), "memory-global") || strings.Contains(string(b), "ANTHROPIC_BASE_URL") {
		t.Errorf("seeded = %s", b)
	}
}

// Sync keeps profiles at parity with the primary home, a CLAUDE_CONFIG_DIR of
// the user's own included; a seed from ~/.claude would win over it forever.
func TestSeedReadsThePrimaryHomeSyncUses(t *testing.T) {
	home := testHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"theme":"stale"}`), 0o600)
	main := filepath.Join(home, ".claude-main")
	_ = os.MkdirAll(main, 0o700)
	_ = os.WriteFile(filepath.Join(main, "settings.json"), []byte(`{"theme":"main"}`), 0o600)
	t.Setenv("CLAUDE_CONFIG_DIR", main)

	prof := filepath.Join(home, "prof")
	_ = os.MkdirAll(prof, 0o700)
	if err := SeedClaudeProfileSettings(prof); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(prof, "settings.json")); !strings.Contains(string(b), `"main"`) {
		t.Errorf("seeded = %s, want the CLAUDE_CONFIG_DIR home's settings", b)
	}
}

func TestProjectBindingAtRootMatches(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := Load()
	_, _ = s.Add(Variant{CLI: "claude", Name: "w", Env: []string{"A=1"}})
	if err := s.Bind("/", "claude", "w"); err != nil {
		t.Fatal(err)
	}
	if got := s.Bound("claude", t.TempDir()); got != "w" {
		t.Errorf("binding under / = %q, want w", got)
	}
}

func TestValidateNameRejectsUnsafeCharacters(t *testing.T) {
	for _, bad := range []string{`a"b`, "zażółć", "a'b", "a$b"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, good := range []string{"work", "my-acct_2", "v1.2"} {
		if err := ValidateName(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
}

// Both ~/Projects and ~/projects spellings of one APFS directory are live in
// shells; a binding made under one must apply under the other.
func TestProjectBindingIgnoresCaseOnACaseInsensitiveFS(t *testing.T) {
	saved := config.CaseInsensitiveFS
	t.Cleanup(func() { config.CaseInsensitiveFS = saved })
	t.Setenv("SWRM_HOME", t.TempDir())
	s, _ := Load()
	_, _ = s.Add(Variant{CLI: "claude", Name: "w", Env: []string{"A=1"}})
	if err := s.Bind("/Users/x/Projects/app", "claude", "w"); err != nil {
		t.Fatal(err)
	}
	config.CaseInsensitiveFS = true
	if got := s.Bound("claude", "/Users/x/projects/app/sub"); got != "w" {
		t.Errorf("binding across case = %q, want w", got)
	}
	config.CaseInsensitiveFS = false
	if got := s.Bound("claude", "/Users/x/projects/app/sub"); got != "" {
		t.Errorf("case-sensitive FS matched another directory: %q", got)
	}
}

// A relative home would resolve against the folder swrm runs in, so Load refuses it.
func TestLoadRefusesARelativeHome(t *testing.T) {
	testHome(t)
	if err := os.MkdirAll(filepath.Dir(StorePath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(StorePath(), []byte("[[variant]]\ncli = \"claude\"\nname = \"work\"\nhome = \"work\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "claude@work") {
		t.Fatalf("err = %v, want one naming claude@work", err)
	}
	if err := os.WriteFile(StorePath(), []byte("[[variant]]\ncli = \"claude\"\nname = \"work\"\nhome = \"~/work\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err != nil {
		t.Errorf("a ~/ home was refused: %v", err)
	}
}

func TestLoadRefusesAnUnknownKey(t *testing.T) {
	testHome(t)
	if err := os.MkdirAll(filepath.Dir(StorePath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(StorePath(), []byte("[[variant]]\ncli = \"claude\"\nname = \"work\"\nhom = \"/p/work\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "variant.hom") {
		t.Fatalf("err = %v, want one naming variant.hom", err)
	}
}

// Update runs fn against a freshly loaded store under a cross-process lock
// and saves the result, so concurrent mutators cannot overwrite each other.
func Update(fn func(*Store) error) error {
	_, err := update(fn)
	return err
}

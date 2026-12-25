// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const primarySettings = `{
  "statusLine": {"type": "command", "command": "/x/statusline.sh"},
  "theme": "dark",
  "skillOverrides": {"brainstorming": "off"},
  "env": {"ANTHROPIC_BASE_URL": "https://provider.example"},
  "providers": {"qwen": {"apiKey": "literal-secret-value"}},
  "advisorModel": "qwen/x",
  "enabledPlugins": {"p@m": true},
  "autoMode": {"allow": ["$defaults"]},
  "permissions": {"allow": ["Bash(ls:*)"]}
}`

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestClaudeSettingsParityFillsOnlyMissingShareableKeys(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	_ = os.WriteFile(src, []byte(primarySettings), 0o600)
	_ = os.WriteFile(dst, []byte(`{"theme": "light", "hooks": {"PreToolUse": []}}`), 0o600)

	added, err := ClaudeSettingsParity(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(added, ","); got != "statusLine,skillOverrides,permissions" {
		t.Errorf("added = %s", got)
	}
	doc := readSettings(t, dst)
	if doc["theme"] != "light" {
		t.Errorf("profile value overwritten: theme = %v", doc["theme"])
	}
	for _, k := range []string{"env", "providers", "advisorModel", "enabledPlugins", "autoMode"} {
		if _, ok := doc[k]; ok {
			t.Errorf("local key %s was copied", k)
		}
	}
	if _, ok := doc["hooks"]; !ok {
		t.Error("profile hooks lost")
	}
	if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}

	before, _ := os.ReadFile(dst)
	again, err := ClaudeSettingsParity(src, dst)
	after, _ := os.ReadFile(dst)
	if err != nil || len(again) != 0 || string(before) != string(after) {
		t.Errorf("second run changed things: added=%v err=%v", again, err)
	}
}

func TestClaudeSettingsParityCreatesMissingProfileFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "new", "settings.json")
	_ = os.WriteFile(src, []byte(primarySettings), 0o600)
	_ = os.MkdirAll(filepath.Dir(dst), 0o700)
	if _, err := ClaudeSettingsParity(src, dst); err != nil {
		t.Fatal(err)
	}
	if doc := readSettings(t, dst); doc["theme"] != "dark" {
		t.Errorf("seeded = %v", doc)
	}
	if _, err := ClaudeSettingsParity(filepath.Join(dir, "absent.json"), filepath.Join(dir, "other.json")); err != nil {
		t.Errorf("missing primary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "other.json")); !os.IsNotExist(err) {
		t.Error("missing primary still wrote a profile file")
	}
}

func TestSyncProfileHomeGetsPrimarySettings(t *testing.T) {
	f := newHomesFixture(t, "work")
	_ = os.WriteFile(filepath.Join(f.def, "settings.json"), []byte(primarySettings), 0o600)
	home := f.homes[0].Home
	_ = os.MkdirAll(home, 0o700)
	_ = os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"theme": "light"}`), 0o600)

	rep, err := f.l.Sync(t.Context(), SyncOptions{
		Registry: f.reg, SwrmBinary: "/usr/local/bin/swrm", DryRun: true,
		Homes: func() ([]ProfileHome, error) { return f.homes, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	var diff string
	for _, d := range rep.Diffs {
		if d.Kind == "settings" {
			diff = d.Text
		}
	}
	if !strings.Contains(diff, "statusLine") || strings.Contains(diff, "provider.example") || strings.Contains(diff, "literal-secret-value") {
		t.Errorf("dry-run settings diff:\n%s", diff)
	}
	if _, ok := readSettings(t, filepath.Join(home, "settings.json"))["statusLine"]; ok {
		t.Error("dry-run wrote the profile settings")
	}

	f.sync()
	doc := readSettings(t, filepath.Join(home, "settings.json"))
	if doc["theme"] != "light" || doc["statusLine"] == nil || doc["permissions"] == nil || doc["env"] != nil {
		t.Errorf("profile settings after sync = %v", doc)
	}
	if rep := f.sync(); len(rep.Lines) != 0 {
		t.Errorf("second sync changed things:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

// Claude Code 2.1.35x reads these auth pins and credential helpers from the
// highest settings source only; copied into a profile they log it in as, or
// pin it to, the default home's org and gateway.
func TestClaudeSettingsParityKeepsAuthPinsHome(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	keys := []string{"forceLoginGatewayUrl", "forceLoginOrgUUIDList", "gatewayInternalNetworks", "inferenceIdpOidc", "allowNestedModelAccessUnderForceLogin", "proxyAuthHelper"}
	doc := map[string]any{"theme": "dark"}
	for _, k := range keys {
		doc[k] = "x"
	}
	data, _ := json.Marshal(doc)
	_ = os.WriteFile(src, data, 0o600)
	_ = os.WriteFile(dst, []byte(`{}`), 0o600)
	if _, err := ClaudeSettingsParity(src, dst); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, dst)
	for _, k := range keys {
		if _, ok := got[k]; ok {
			t.Errorf("%s travelled into the profile", k)
		}
	}
	if got["theme"] != "dark" {
		t.Errorf("shareable key did not travel: %v", got)
	}
}

func TestClaudeSettingsLocalKeepsGCPAuthRefresh(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	_ = os.WriteFile(src, []byte(`{"gcpAuthRefresh":"gcloud auth login","theme":"dark"}`), 0o600)
	_ = os.WriteFile(dst, []byte(`{}`), 0o600)
	if _, err := ClaudeSettingsParity(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, ok := readSettings(t, dst)["gcpAuthRefresh"]; ok {
		t.Error("gcpAuthRefresh travelled")
	}
}

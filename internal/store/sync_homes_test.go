// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

type homeStub struct {
	syncStub
}

func homeTargets(home string) adapter.ConfigTargets {
	return adapter.ConfigTargets{
		SkillsDir:     filepath.Join(home, "skills"),
		RulesFile:     filepath.Join(home, "CLAUDE.md"),
		RulesStrategy: adapter.ManagedBlock,
		MCP:           adapter.MCPConfigSpec{Path: filepath.Join(home, ".claude.json"), Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"},
		Hooks: adapter.HooksSpec{
			ConfigPath: filepath.Join(home, "settings.json"),
			Contract:   adapter.HooksExitCode,
			Payload:    adapter.HookPayloadPreToolUse,
			Binding:    adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse", Matcher: "Bash"},
		},
	}
}

func (h homeStub) ForHome(home string) adapter.Adapter {
	return syncStub{id: h.id, t: homeTargets(home)}
}

type homesFixture struct {
	t       *testing.T
	l       Layout
	reg     adapter.Registry
	def     string
	homes   []ProfileHome
	homeErr error
}

func newHomesFixture(t *testing.T, profiles ...string) *homesFixture {
	t.Helper()
	l := testLayout(t)
	root := t.TempDir()
	f := &homesFixture{t: t, l: l, def: filepath.Join(root, "default")}
	for _, p := range profiles {
		f.homes = append(f.homes, ProfileHome{CLI: "claude", Name: p, Home: filepath.Join(root, p)})
	}
	if err := os.MkdirAll(f.def, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.def, "CLAUDE.md"), []byte("# rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"a": {Command: "echo", Args: []string{"a"}},
		"b": {Command: "echo", Args: []string{"b"}},
		"c": {Command: "echo", Args: []string{"c"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	addSkill(t, l, "s1")
	writeHookPolicy(t, l, "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	f.reg = syncRegistry(t, homeStub{syncStub{id: "claude", t: homeTargets(f.def)}})
	return f
}

func (f *homesFixture) sync() SyncReport {
	f.t.Helper()
	rep, err := f.l.Sync(context.Background(), SyncOptions{
		Registry:   f.reg,
		SwrmBinary: "/usr/local/bin/swrm",
		Homes:      func() ([]ProfileHome, error) { return f.homes, f.homeErr },
	})
	if err != nil {
		f.t.Fatal(err)
	}
	if len(rep.Errs) > 0 {
		f.t.Fatalf("errs: %v", rep.Errs)
	}
	return rep
}

func claudeServers(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Servers
}

func editServers(t *testing.T, home string, fn func(map[string]any)) {
	t.Helper()
	path := filepath.Join(home, ".claude.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	fn(doc["mcpServers"].(map[string]any))
	out, _ := json.Marshal(doc)
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSyncProfileHomeGetsRulesMCPSkillsAndHooks(t *testing.T) {
	f := newHomesFixture(t, "work")
	rep := f.sync()
	home := f.homes[0].Home

	if got, _ := os.ReadFile(filepath.Join(home, "CLAUDE.md")); !strings.Contains(string(got), MarkdownMarkers.Start) {
		t.Errorf("profile rules block missing:\n%s", got)
	}
	if n := len(claudeServers(t, home)); n != 3 {
		t.Errorf("profile MCP servers = %d, want 3", n)
	}
	if _, err := os.Lstat(filepath.Join(home, "skills", "s1")); err != nil {
		t.Errorf("profile skill not linked: %v", err)
	}
	settings, _ := os.ReadFile(filepath.Join(home, "settings.json"))
	policy, _ := filepath.Abs(f.l.HookPolicyPath())
	if !strings.Contains(string(settings), "--policy") || !strings.Contains(string(settings), policy) || !strings.Contains(string(settings), "--cli claude ") {
		t.Errorf("profile hook missing or unpinned:\n%s", settings)
	}
	if !strings.Contains(strings.Join(rep.Lines, "\n"), "claude@work") {
		t.Errorf("report does not name the home:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestSyncProfileHomeIsIdempotent(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.sync()
	rep := f.sync()
	if len(rep.Lines) != 0 {
		t.Errorf("second sync changed things:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if notes := strings.Join(rep.Notes, "\n"); strings.Contains(notes, "edited by hand") || strings.Contains(notes, "differs in") || strings.Contains(notes, "can't model") {
		t.Errorf("steady state raised notes:\n%s", notes)
	}
}

func TestSyncProfileHomeHandEditedRulesBlockIsBackedUp(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.sync()
	path := filepath.Join(f.homes[0].Home, "CLAUDE.md")
	data, _ := os.ReadFile(path)
	edited := strings.Replace(string(data), "# rules", "# rules\nmy own line", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := f.sync()
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "claude@work") || !strings.Contains(notes, "edited by hand") {
		t.Errorf("hand edit in the profile's block not reported:\n%s", notes)
	}
}

func TestSyncProfileHomeEqualToDefaultIsNotDoubled(t *testing.T) {
	f := newHomesFixture(t)
	f.homes = []ProfileHome{{CLI: "claude", Name: "same", Home: f.def}}
	rep := f.sync()
	if strings.Contains(strings.Join(rep.Lines, "\n"), "claude@same") {
		t.Errorf("default home synced twice:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestSyncProfileHomesKeepSeparateBaselines(t *testing.T) {
	f := newHomesFixture(t, "work", "play")
	f.sync()
	lock, err := LoadLock(f.l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{f.def, f.homes[0].Home, f.homes[1].Home} {
		if n := len(lock.Baseline("claude", "mcp", filepath.Join(home, ".claude.json"))); n != 3 {
			t.Errorf("baseline for %s has %d items, want 3", home, n)
		}
	}
}

func TestSyncProfileHomeDeletionIsPropagated(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.sync()
	editServers(t, f.homes[0].Home, func(s map[string]any) { delete(s, "c") })
	rep := f.sync()
	if !strings.Contains(strings.Join(rep.Lines, "\n"), "deleted in claude@work") {
		t.Errorf("deletion not reported against the home:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if _, ok := claudeServers(t, f.def)["c"]; ok {
		t.Error("deletion in the profile home did not reach the default home")
	}
	defs, _ := f.l.LoadMCPDefs()
	if _, ok := defs.Servers["c"]; ok {
		t.Error("deleted server still in the store")
	}
}

func TestSyncAdoptsServerAddedInsideProfileHome(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.sync()
	editServers(t, f.homes[0].Home, func(s map[string]any) {
		s["extra"] = map[string]any{"command": "echo", "args": []string{"x"}}
	})
	f.sync()
	if _, ok := claudeServers(t, f.def)["extra"]; !ok {
		t.Error("server added in the profile home was not adopted and shared")
	}
}

func TestSyncProfileHomesLoadFailureStillSyncsDefault(t *testing.T) {
	f := newHomesFixture(t, "work")
	f.homeErr = errors.New("variants.toml: bad")
	rep := f.sync()
	if n := len(claudeServers(t, f.def)); n != 3 {
		t.Errorf("default home not synced: %d servers", n)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "variants.toml: bad") {
		t.Errorf("load failure not noted: %v", rep.Notes)
	}
	if _, err := os.Stat(f.homes[0].Home); err == nil {
		t.Error("profile home written despite the load failure")
	}
}

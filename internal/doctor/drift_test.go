// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// doctorLayout is an initialized store in a scratch directory.
func doctorLayout(t *testing.T) store.Layout {
	t.Helper()
	t.Setenv("SWRM_HOME", filepath.Join(t.TempDir(), "swrm"))
	l := store.Layout{Root: filepath.Join(t.TempDir(), "store")}
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	return l
}

// A hand-edited hook entry is reported: a guard that silently stops running lets commands through.
func TestHooksDriftIsReported(t *testing.T) {
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"no-rm-rf\"\ndecision = \"deny\"\nmatch = [\"rm -rf *\"]\n")
	target := filepath.Join(t.TempDir(), "settings.json")
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{
		ConfigPath: target,
		ScriptDir:  filepath.Join(t.TempDir(), "hooks"),
		Contract:   adapter.HooksExitCode,
	}}

	if got := hooksCheck(l, &store.Lock{}, "claude", targets, "swrm"); got.Status != Warn {
		t.Errorf("unsynced hooks reported %v, want a warning", got.Status)
	}

	// Materialize and record it the way the sync orchestrator does — the
	// individual sync functions write the file, the engine writes the lock.
	bin := fakeBinary(t)
	payload, _, _, err := l.SyncHooks("claude", targets, bin, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("claude", "hooks", targets.Hooks.ConfigPath, payload)
	if got := hooksCheck(l, lock, "claude", targets, bin); got.Status != OK {
		t.Fatalf("a freshly synced hook config reported %v: %s", got.Status, got.Detail)
	}

	// Now edit it away, the way a CLI's own settings UI would.
	if err := os.WriteFile(target, []byte(`{"hooks":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := hooksCheck(l, lock, "claude", targets, bin); got.Status == OK {
		t.Errorf("hooks removed by hand still reported OK: %+v", got)
	}
}

func fakeBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "swrm")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// A hook pinned to a swrm that is gone exits 2 on every tool call, which looks
// like a guard working and is really every command blocked (or, in an older
// entry, every command unguarded) — drift against the lock cannot see it.
func TestHooksPinnedToMissingBinaryWarn(t *testing.T) {
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"no-rm-rf\"\ndecision = \"deny\"\nmatch = [\"rm -rf *\"]\n")
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{
		ConfigPath: filepath.Join(t.TempDir(), "settings.json"),
		Contract:   adapter.HooksExitCode,
	}}
	gone := filepath.Join(t.TempDir(), "gone", "swrm")
	payload, _, _, err := l.SyncHooks("claude", targets, gone, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("claude", "hooks", targets.Hooks.ConfigPath, payload)
	got := hooksCheck(l, lock, "claude", targets, gone)
	if got.Status != Warn || !strings.Contains(got.Detail, gone) {
		t.Errorf("missing pinned binary: %+v", got)
	}

	notExec := filepath.Join(t.TempDir(), "swrm")
	if err := os.WriteFile(notExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	payload, _, _, _ = l.SyncHooks("claude", targets, notExec, false)
	lock.Record("claude", "hooks", targets.Hooks.ConfigPath, payload)
	if got := hooksCheck(l, lock, "claude", targets, notExec); got.Status != Warn {
		t.Errorf("non-executable pinned binary: %+v", got)
	}
}

// A hand-edited swrm-owned MCP entry is reported as drift.
func TestMCPDriftIsReported(t *testing.T) {
	l := doctorLayout(t)
	defs := &store.MCPDefs{}
	if err := defs.Set("tavily", store.MCPDef{Command: "npx", Args: []string{"-y", "tavily-mcp"}}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	m := &store.Manifest{}

	payload, _, _, err := l.SyncMCP("claude", targets, m, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("claude", "mcp", targets.MCP.Path, payload)
	if got := mcpCheck(l, lock, targetsStub{id: "claude", t: targets}, store.PluginContents{}, m); got.Status != OK {
		t.Fatalf("a freshly synced MCP config reported %v: %s", got.Status, got.Detail)
	}

	if err := os.WriteFile(target, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mcpCheck(l, lock, targetsStub{id: "claude", t: targets}, store.PluginContents{}, m); got.Status == OK {
		t.Errorf("a removed managed MCP entry still reported OK: %+v", got)
	}
}

// A hand-written MCP entry that shares a store server's name is reported as a collision.
func TestMCPNameCollisionIsReported(t *testing.T) {
	l := doctorLayout(t)
	defs := &store.MCPDefs{}
	if err := defs.Set("tavily", store.MCPDef{Command: "npx"}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}

	if err := os.WriteFile(target,
		[]byte(`{"mcpServers":{"tavily":{"command":"my-own-tavily"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := mcpCollisionCheck(l, "claude", targets)
	if got.Status != Warn {
		t.Fatalf("a name collision reported %v, want a warning", got.Status)
	}
	if !strings.Contains(got.Detail, "tavily") {
		t.Errorf("detail = %q, want it to name the clashing server", got.Detail)
	}

	if err := os.WriteFile(target,
		[]byte(`{"mcpServers":{"mine":{"command":"my-own"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mcpCollisionCheck(l, "claude", targets); got.Status != OK {
		t.Errorf("no collision reported %v: %s", got.Status, got.Detail)
	}
}

func writePolicy(t *testing.T, l store.Layout, body string) {
	t.Helper()
	path := l.HookPolicyPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDriftCheckDistinguishesStaleFromExternalEdit(t *testing.T) {
	l := doctorLayout(t)
	defs := &store.MCPDefs{}
	if err := defs.Set("tavily", store.MCPDef{Command: "npx", Args: []string{"tavily"}}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	m := &store.Manifest{}

	payload, _, _, err := l.SyncMCP("cursor", targets, m, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("cursor", "mcp", targets.MCP.Path, payload)

	if got := mcpCheck(l, lock, targetsStub{id: "cursor", t: targets}, store.PluginContents{}, m); got.Status != OK {
		t.Fatalf("expected OK, got %+v", got)
	}

	// 1. Store updates canonical MCP (e.g. adding a server). The target file is UNTOUCHED.
	if err := defs.Set("context7", store.MCPDef{URL: "https://context7.com"}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	got := mcpCheck(l, lock, targetsStub{id: "cursor", t: targets}, store.PluginContents{}, m)
	if got.Status != Warn {
		t.Fatalf("expected Warn, got %+v", got)
	}
	if !strings.Contains(got.Detail, "stale") {
		t.Errorf("detail = %q, want it to say 'stale', NOT 'edited outside swrm'", got.Detail)
	}

	// 2. Resync to bring it back to OK.
	payload, _, _, err = l.SyncMCP("cursor", targets, m, false)
	if err != nil {
		t.Fatal(err)
	}
	lock.Record("cursor", "mcp", targets.MCP.Path, payload)
	if got := mcpCheck(l, lock, targetsStub{id: "cursor", t: targets}, store.PluginContents{}, m); got.Status != OK {
		t.Fatalf("expected OK after resync, got %+v", got)
	}

	// 3. User edits the managed region directly in the file.
	edited := strings.Replace(string(payload), `"npx"`, `"bunx"`, 1)
	if err := os.WriteFile(target, []byte(fmt.Sprintf(`{"mcpServers":%s}`, edited)), 0o644); err != nil {
		t.Fatal(err)
	}
	got = mcpCheck(l, lock, targetsStub{id: "cursor", t: targets}, store.PluginContents{}, m)
	if got.Status != Warn {
		t.Fatalf("expected Warn, got %+v", got)
	}
	if !strings.Contains(got.Detail, "edited outside swrm") {
		t.Errorf("detail = %q, want 'edited outside swrm'", got.Detail)
	}
}

func TestMCPCollisionCheckHasSyncTreatment(t *testing.T) {
	l := doctorLayout(t)
	defs := &store.MCPDefs{}
	if err := defs.Set("brave-search", store.MCPDef{Command: "mcp-server-brave-search"}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(t.TempDir(), "mcp.json")
	// Foreign entry with npx command
	foreignJSON := `{"mcpServers":{"brave-search":{"command":"npx","args":["-y","@brave/brave-search-mcp-server"]}}}`
	if err := os.WriteFile(target, []byte(foreignJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}

	chk := mcpCollisionCheck(l, "antigravity", targets)
	if chk.Status != Warn {
		t.Fatalf("expected Warn, got %+v", chk)
	}
	if chk.Treatment != TreatmentSync {
		t.Errorf("chk.Treatment = %v, want TreatmentSync", chk.Treatment)
	}
	if !strings.Contains(chk.Detail, "swrm sync --reconcile") {
		t.Errorf("detail = %q, want mention of 'swrm sync --reconcile'", chk.Detail)
	}
}

// targetsStub is an adapter that is nothing but an id and its targets.
type targetsStub struct {
	adapter.Adapter
	id string
	t  adapter.ConfigTargets
}

func (s targetsStub) Info() adapter.CLIInfo                { return adapter.CLIInfo{ID: s.id} }
func (s targetsStub) ConfigTargets() adapter.ConfigTargets { return s.t }

func TestProfileSyncChecksUsesCliIDForLockAndProfileLabel(t *testing.T) {
	l := doctorLayout(t)
	home := t.TempDir()
	targets := adapter.ConfigTargets{
		SkillsDir:     filepath.Join(home, "skills"),
		RulesFile:     filepath.Join(home, "CLAUDE.md"),
		RulesStrategy: adapter.ManagedBlock,
		MCP:           adapter.MCPConfigSpec{Path: filepath.Join(home, ".claude.json"), Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"},
		Hooks:         adapter.HooksSpec{ConfigPath: filepath.Join(home, "settings.json"), Contract: adapter.HooksExitCode},
	}
	if err := os.WriteFile(l.RulesFile(), []byte("# rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	payload, _, _, err := l.SyncRules("claude", targets, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("claude", "rules", targets.RulesFile, payload)

	checks := profileSyncChecks(l, lock, targetsStub{id: "claude", t: targets}, "claude", "claude@work", store.PluginContents{}, &store.Manifest{}, "claude", filepath.Join(t.TempDir(), "CLAUDE.md"))
	var rulesChk *Check
	for i := range checks {
		if checks[i].CLI != "claude@work" {
			t.Errorf("check %s CLI = %q, want claude@work", checks[i].Name, checks[i].CLI)
		}
		if checks[i].Name == "rules" {
			rulesChk = &checks[i]
		}
	}
	if rulesChk == nil || rulesChk.Status != OK {
		t.Fatalf("profile rules check = %+v, want OK", rulesChk)
	}
}

func TestHooksRelativeBinaryWarnsWithoutTreatment(t *testing.T) {
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"no-rm-rf\"\ndecision = \"deny\"\nmatch = [\"rm -rf *\"]\n")
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{
		ConfigPath: filepath.Join(t.TempDir(), "settings.json"),
		Contract:   adapter.HooksExitCode,
	}}
	lock := &store.Lock{}
	lock.Record("claude", "hooks", targets.Hooks.ConfigPath, "x")
	got := hooksCheck(l, lock, "claude", targets, "swrm")
	if got.Status != Warn || got.Treatment != TreatmentNone {
		t.Errorf("relative swrm binary: %+v, want a warning with no treatment", got)
	}
}

type homeScopedStub struct {
	targetsStub
}

func (s homeScopedStub) ForHome(home string) adapter.Adapter {
	return targetsStub{id: s.id, t: adapter.ConfigTargets{RulesFile: filepath.Join(home, "CLAUDE.md")}}
}

func TestVariantProfileChecksDedupeSharedHomes(t *testing.T) {
	l := doctorLayout(t)
	def := t.TempDir()
	shared := t.TempDir()
	a := homeScopedStub{targetsStub{id: "claude", t: adapter.ConfigTargets{RulesFile: filepath.Join(def, "CLAUDE.md")}}}
	variants := []variant.Variant{
		{CLI: "claude", Name: "a", Home: shared},
		{CLI: "claude", Name: "b", Home: shared + "/"},
		{CLI: "claude", Name: "c", Home: def},
	}
	checks := variantProfileChecks(l, &store.Lock{}, a, "claude", def, variants, store.PluginContents{}, &store.Manifest{}, "claude", "")
	labels := map[string]bool{}
	for _, c := range checks {
		labels[c.CLI] = true
	}
	if len(labels) != 1 || !labels["claude@a"] {
		t.Errorf("profile check labels = %v, want only claude@a", labels)
	}
}

func TestHooksPermissionMapDrift(t *testing.T) {
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"pip\"\ndecision = \"deny\"\nmatch = [\"pip install*\"]\n")
	target := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(target, []byte(`{"permission":{"bash":{"*":"allow"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: target, Contract: adapter.HooksPermissionMap}}
	lock := &store.Lock{}
	if got := hooksCheck(l, lock, "opencode", targets, "swrm"); got.Status != Warn || got.Treatment != TreatmentSync {
		t.Fatalf("unsynced permission map reported %+v, want a sync warning", got)
	}
	r, err := l.SyncPermissionMap("opencode", targets, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	lock.Set("opencode", "hooks", target, r.Payload)
	lock.SetBaseline("opencode", "hooks", target, r.Items)
	if got := hooksCheck(l, lock, "opencode", targets, "swrm"); got.Status != OK {
		t.Fatalf("synced permission map reported %+v", got)
	}
	if err := os.WriteFile(target, []byte(`{"permission":{"bash":{"pip install*":"deny","*":"allow"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := hooksCheck(l, lock, "opencode", targets, "swrm"); got.Status != Warn {
		t.Errorf("a deny shadowed by a later allow reported %+v", got)
	}
}

func TestUninstalledCLIWarnsOnlyWhenSomethingUsesIt(t *testing.T) {
	if got := notInstalledCheck("cursor", &variant.Store{}); got.Status != Skip {
		t.Errorf("unused uninstalled CLI reported %+v, want a skip", got)
	}
	withVariant := &variant.Store{Variants: []variant.Variant{{CLI: "cursor", Name: "work"}}}
	if got := notInstalledCheck("cursor", withVariant); got.Status != Warn || got.Treatment != TreatmentInstall {
		t.Errorf("uninstalled CLI with a variant reported %+v, want an install warning", got)
	}
	bound := &variant.Store{Projects: map[string]map[string]string{"/p": {"cursor": "work"}}}
	if got := notInstalledCheck("cursor", bound); got.Status != Warn {
		t.Errorf("uninstalled CLI with a project binding reported %+v, want a warning", got)
	}
}

func TestAgyProfileWithoutTheGuardWarns(t *testing.T) {
	l := doctorLayout(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writePolicy(t, l, "[[rule]]\nid = \"pip\"\ndecision = \"deny\"\nmatch = [\"pip install*\"]\n")
	global := filepath.Join(home, ".gemini", "config", "hooks.json")
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: global, Contract: adapter.HooksJSON,
		Binding: adapter.HookBinding{RootKey: "swrm", Event: "PreToolUse", Matcher: "run_command"}}}
	if _, _, _, err := l.SyncHooks("antigravity", targets, fakeBinary(t), false); err != nil {
		t.Fatal(err)
	}
	linked, own, fresh := t.TempDir(), t.TempDir(), t.TempDir()
	for dir, mk := range map[string]func(string) error{
		linked: func(p string) error { return os.Symlink(global, p) },
		own:    func(p string) error { return os.WriteFile(p, []byte(`{}`), 0o644) },
	} {
		p := filepath.Join(dir, ".gemini", "config", "hooks.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mk(p); err != nil {
			t.Fatal(err)
		}
	}
	got := agyProfileGuardChecks(l, "antigravity", targets, []variant.Variant{
		{CLI: "antigravity", Name: "linked", Home: linked},
		{CLI: "antigravity", Name: "own", Home: own},
		{CLI: "antigravity", Name: "fresh", Home: fresh},
		{CLI: "antigravity", Name: "token-only"},
	})
	var labels []string
	for _, c := range got {
		labels = append(labels, c.CLI)
	}
	if strings.Join(labels, ",") != "antigravity@own,antigravity@fresh" {
		t.Errorf("warned for %v, want the profile with its own file and the never-launched one", labels)
	}
}

func TestHooksPermissionMapShadowedByOpenCode2PermissionsWarns(t *testing.T) {
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"pip\"\ndecision = \"deny\"\nmatch = [\"pip install*\"]\n")
	target := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(target, []byte(`{"permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: target, Contract: adapter.HooksPermissionMap}}
	r, err := l.SyncPermissionMap("opencode", targets, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Set("opencode", "hooks", target, r.Payload)
	lock.SetBaseline("opencode", "hooks", target, r.Items)
	if got := hooksCheck(l, lock, "opencode", targets, "swrm"); got.Status != Warn || !strings.Contains(got.Detail, "permissions") {
		t.Errorf("a synced map under a 2.x permissions list reported %+v", got)
	}
}

// An owned entry sync has frozen (settings swrm cannot model) never receives a
// store change, so doctor must not say it is in sync.
func TestFrozenMCPEntryIsNotInSync(t *testing.T) {
	l := doctorLayout(t)
	defs := &store.MCPDefs{}
	if err := defs.Set("tavily", store.MCPDef{Command: "npx", Args: []string{"-y", "tavily-mcp"}}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	m := &store.Manifest{}
	payload, _, _, err := l.SyncMCP("claude", targets, m, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("claude", "mcp", targets.MCP.Path, payload)
	data, _ := os.ReadFile(target)
	frozen := strings.Replace(string(data), `"_swrm_managed": true`, `"_swrm_managed": true, "timeout": 30`, 1)
	if err := os.WriteFile(target, []byte(frozen), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := defs.Set("tavily", store.MCPDef{Command: "npx", Args: []string{"-y", "tavily-mcp@2"}}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	if got := mcpCheck(l, lock, targetsStub{id: "claude", t: targets}, store.PluginContents{}, m); got.Status == OK {
		t.Errorf("a frozen entry reported OK: %+v", got)
	}
}

// The run is in place and unchanged, and OpenCode still ignores it.
func TestHooksPermissionMapBeatenByALaterKeyWarns(t *testing.T) {
	for name, files := range map[string][2]string{
		"later key":      {`{"permission":{"bash":{"pip install*":"deny"},"*":"allow"}}`, ""},
		"opencode.jsonc": {`{"permission":{"bash":{"pip install*":"deny"}}}`, `{"permission":{"bash":"allow"}} // mine`},
	} {
		l := doctorLayout(t)
		writePolicy(t, l, "[[rule]]\nid = \"pip\"\ndecision = \"deny\"\nmatch = [\"pip install*\"]\n")
		target := filepath.Join(t.TempDir(), "opencode.json")
		if err := os.WriteFile(target, []byte(files[0]), 0o644); err != nil {
			t.Fatal(err)
		}
		if files[1] != "" {
			if err := os.WriteFile(target+"c", []byte(files[1]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: target, Contract: adapter.HooksPermissionMap}}
		if got := hooksCheck(l, &store.Lock{}, "opencode", targets, "swrm"); got.Status != Warn || !strings.Contains(got.Detail, "opencode.json") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

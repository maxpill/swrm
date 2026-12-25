// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// detectedStub is a targetsStub a sync or a doctor run finds installed.
type detectedStub struct {
	targetsStub
	version string
}

func (s detectedStub) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true, BinaryPath: "/opt/" + s.id, Version: s.version}, nil
}

func syncStubs(t *testing.T, l store.Layout, stubs ...adapter.Adapter) *store.Lock {
	t.Helper()
	reg, err := adapter.NewRegistry(stubs...)
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := l.Sync(context.Background(), store.SyncOptions{Registry: reg}); err != nil || len(rep.Errs) > 0 {
		t.Fatal(err, rep.Errs)
	}
	lock, err := store.LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An installed CLI whose --version check fails must warn.
func TestCLIWithoutAVersionWarns(t *testing.T) {
	l := doctorLayout(t)
	saved := adapter.All()
	adapter.Reset([]adapter.Adapter{detectedStub{targetsStub: targetsStub{id: "broken"}}, detectedStub{targetsStub{id: "fine"}, "1.2.3"}})
	t.Cleanup(func() { adapter.Reset(saved) })

	got := map[string]Check{}
	for _, c := range Run(context.Background(), l) {
		if c.Name == "installed" {
			got[c.CLI] = c
		}
	}
	if c := got["broken"]; c.Status != Warn || !strings.Contains(c.Detail, "/opt/broken --version") {
		t.Errorf("broken: %+v", c)
	}
	if c := got["fine"]; c.Status != OK || c.Detail != "1.2.3" {
		t.Errorf("fine: %+v", c)
	}
}

// "permission": "allow" is valid OpenCode, and the guard is simply not there.
func TestPermissionThatCannotCarryTheGuardWarns(t *testing.T) {
	l := doctorLayout(t)
	target := filepath.Join(t.TempDir(), "opencode.json")
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: target, Contract: adapter.HooksPermissionMap}}
	check := func(rule, body string) Check {
		t.Helper()
		writePolicy(t, l, "[[rule]]\nid = \"pip\"\ndecision = \"deny\"\n"+rule+"\n")
		mustWrite(t, target, body)
		return hooksCheck(l, &store.Lock{}, "opencode", targets, "swrm")
	}
	glob := `match = ["pip install*"]`
	for _, body := range []string{`{"permission":"allow"}`, `{"permission":{"bash":["x"]}}`} {
		if got := check(glob, body); got.Status != Warn || got.Treatment != TreatmentNone || !strings.Contains(got.Detail, "not an object") {
			t.Errorf("%s: %+v", body, got)
		}
	}
	if got := check("match = [\"^pip\"]\nmatch_type = \"regex\"", `{"permission":"allow"}`); got.Status != Skip {
		t.Errorf("nothing to carry: %+v", got)
	}
}

// An unreadable Codex config.toml must warn: it decides whether the guard runs.
func TestUnreadableHookTrustWarns(t *testing.T) {
	l, lock, targets, bin := syncedClaudeHooks(t)
	targets.Hooks.TrustConfig = filepath.Join(t.TempDir(), "config.toml")
	mustWrite(t, targets.Hooks.TrustConfig, "[hooks\n")
	if got := hooksCheck(l, lock, "claude", targets, bin); got.Status != Warn || !strings.Contains(got.Detail, targets.Hooks.TrustConfig) {
		t.Errorf("got %+v", got)
	}
}

// A command or agent edited in the store but not yet synced must warn.
func TestStaleCommandsAndAgentsWarn(t *testing.T) {
	home := t.TempDir()
	claude := detectedStub{targetsStub{id: "claude", t: adapter.ConfigTargets{
		Commands: adapter.CommandsSpec{Dir: filepath.Join(home, "claude", "commands"), Format: adapter.CommandsClaudeMD},
		Agents:   adapter.AgentsSpec{Dir: filepath.Join(home, "claude", "agents"), Format: adapter.AgentsClaudeMD},
	}}, "1"}
	codex := detectedStub{targetsStub{id: "codex", t: adapter.ConfigTargets{
		SkillsDir: filepath.Join(home, "codex", "skills"),
		Commands:  adapter.CommandsSpec{Format: adapter.CommandsAsSkills},
		Agents:    adapter.AgentsSpec{Dir: filepath.Join(home, "codex", "agents"), Format: adapter.AgentsCodexTOML},
	}}, "1"}
	l := doctorLayout(t)
	item := func(body string) string { return "---\nname: go\ndescription: d\n---\n" + body + "\n" }
	mustWrite(t, l.CommandPath("go"), item("one"))
	mustWrite(t, l.AgentPath("go"), item("one"))
	m := &store.Manifest{}
	each := func(lock *store.Lock, want func(a adapter.Adapter, kind string, c Check)) {
		t.Helper()
		for _, a := range []adapter.Adapter{claude, codex} {
			for _, kind := range []string{"command", "agent"} {
				want(a, kind, itemsCheck(l, lock, kind, a.Info().ID, a.ConfigTargets(), m))
			}
		}
	}
	wantOK := func(a adapter.Adapter, kind string, c Check) {
		t.Helper()
		if c.Status != OK {
			t.Errorf("%s %s: %+v, want OK", a.Info().ID, kind, c)
		}
	}

	lock := syncStubs(t, l, claude, codex)
	each(lock, wantOK)

	mustWrite(t, l.CommandPath("go"), item("two"))
	mustWrite(t, l.AgentPath("go"), item("two"))
	each(lock, func(a adapter.Adapter, kind string, c Check) {
		if c.Status != Warn || c.Treatment != TreatmentSync || !strings.Contains(c.Detail, "1 stale") {
			t.Errorf("%s %s: %+v, want stale", a.Info().ID, kind, c)
		}
	})
	lock = syncStubs(t, l, claude, codex)
	each(lock, wantOK)

	// A hand edit stays as it is after every sync, so it is not stale.
	path := filepath.Join(claude.t.Agents.Dir, "go.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, string(data)+"\nmine\n")
	mustWrite(t, l.AgentPath("go"), item("three"))
	lock = syncStubs(t, l, claude, codex)
	each(lock, wantOK)
}

// Two CLIs on one agents dir get one render; the other's is not stale.
func TestSharedItemsDirIsNotStale(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	a := detectedStub{targetsStub{id: "claude", t: adapter.ConfigTargets{Agents: adapter.AgentsSpec{Dir: dir, Format: adapter.AgentsClaudeMD}}}, "1"}
	b := detectedStub{targetsStub{id: "opencode", t: adapter.ConfigTargets{Agents: adapter.AgentsSpec{Dir: dir, Format: adapter.AgentsOpenCodeMD}}}, "1"}
	l := doctorLayout(t)
	mustWrite(t, l.AgentPath("go"), "---\nname: go\ndescription: d\n---\nbody\n")
	lock := syncStubs(t, l, a, b)
	for _, s := range []detectedStub{a, b} {
		if c := itemsCheck(l, lock, "agent", s.id, s.t, &store.Manifest{}); c.Status != OK {
			t.Errorf("%s: %+v", s.id, c)
		}
	}
}

// A lost Codex marker, such as after `codex mcp remove`, must make doctor offer a sync.
func TestLostCodexMarkerOffersSync(t *testing.T) {
	l := doctorLayout(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	codex := detectedStub{targetsStub{id: "codex", t: adapter.ConfigTargets{
		MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"},
	}}, "1"}
	if err := (&store.MCPDefs{Servers: map[string]store.MCPDef{"a": {Command: "x"}, "b": {Command: "y"}}}).Save(l); err != nil {
		t.Fatal(err)
	}
	lock := syncStubs(t, l, codex)
	check := func() Check {
		return mcpCheck(l, lock, codex, store.PluginContents{}, &store.Manifest{})
	}
	if c := check(); c.Status != OK {
		t.Fatalf("synced: %+v", c)
	}
	data, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, cfg, strings.Replace(string(data), store.TOMLMarkers.Start+"\n", "", 1))
	if c := check(); c.Status != Warn || c.Treatment != TreatmentSync || !strings.Contains(c.Detail, "marker") {
		t.Errorf("lost marker: %+v", c)
	}
	if c := mcpCollisionCheck(l, "codex", codex.t); c.Status != OK {
		t.Errorf("swrm's own servers read as hand-written: %+v", c)
	}
	mustWrite(t, cfg, store.TOMLMarkers.Start+"\n"+string(data))
	if c := check(); c.Status != Fail {
		t.Errorf("two start markers: %+v", c)
	}
}

// profiledCLI answers who is signed in from the home it is launched with.
type profiledCLI struct {
	detectedStub
	accounts map[string]string
}

func (s profiledCLI) AuthStatus(_ context.Context, env []string) (adapter.Auth, error) {
	home, _ := adapter.EnvValue(env, "CODEX_HOME")
	who, ok := s.accounts[filepath.Base(home)]
	if !ok {
		return adapter.Auth{}, errors.New("codex did not say")
	}
	return adapter.Auth{SignedIn: who != "", Account: who}, nil
}

func TestProfilesSignedOutOrOnOneAccountWarn(t *testing.T) {
	doctorLayout(t)
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })
	homes := t.TempDir()
	adapter.Reset([]adapter.Adapter{profiledCLI{
		detectedStub: detectedStub{targetsStub: targetsStub{id: "codex"}, version: "1"},
		accounts:     map[string]string{".": "me@example.com", "other": "you@example.com", "same": "me@example.com", "out": ""},
	}})
	vs := &variant.Store{}
	for _, name := range []string{"other", "same", "out", "mute"} {
		vs.Variants = append(vs.Variants, variant.Variant{CLI: "codex", Name: name, Home: filepath.Join(homes, name)})
	}
	vs.Variants = append(vs.Variants, variant.Variant{CLI: "codex", Name: "bare"},
		variant.Variant{CLI: "codex", Name: "relay", Env: []string{"KEY=$SWRM_TEST_UNSET"}})

	rows := profileChecks(t.Context(), vs, map[string]adapter.Detection{"codex": {Installed: true}})["codex"]
	want := []struct {
		name   string
		status Status
		detail string
	}{
		{"@bare", Warn, "no home, env or token: it launches exactly like standard"},
		{"@mute", Skip, "codex did not say"},
		{"@other", OK, "you@example.com"},
		{"@out", Warn, "signed out — `swrm profile login codex@out`"},
		{"@relay", Warn, "KEY references $SWRM_TEST_UNSET"},
		{"@same", Warn, "same account as @standard"},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i, w := range want {
		if r := rows[i]; r.Name != w.name || r.Status != w.status || !strings.HasPrefix(r.Detail, w.detail) {
			t.Errorf("row %d = %s %v %q, want %s %v %q", i, r.Name, r.Status, r.Detail, w.name, w.status, w.detail)
		}
	}
	if got := profileChecks(t.Context(), vs, nil); len(got) != 0 {
		t.Errorf("an uninstalled CLI was asked: %+v", got)
	}
}

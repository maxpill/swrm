// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func keepEnvSpec(t *testing.T) (Layout, adapter.ConfigTargets) {
	t.Helper()
	l := testLayout(t)
	target := filepath.Join(t.TempDir(), "mcp.json")
	return l, adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
}

func saveDef(t *testing.T, l Layout, def MCPDef) {
	t.Helper()
	if err := (&MCPDefs{Servers: map[string]MCPDef{"foo": def}}).Save(l); err != nil {
		t.Fatal(err)
	}
}

func authHeader(t *testing.T, path string) string {
	t.Helper()
	data, _ := os.ReadFile(path)
	var doc struct {
		Servers map[string]struct {
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Servers["foo"].Headers["Authorization"]
}

// A literal token is kept when its variable is unset, but never moves to
// another address or another variable's slot.
func TestKeepUnsetEnvStaysWithItsAddressAndVariable(t *testing.T) {
	l, spec := keepEnvSpec(t)
	t.Setenv("A_TOKEN", "secret-a")
	saveDef(t, l, MCPDef{URL: "https://one.example/mcp", Env: []string{"A_TOKEN"}})
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	if got := authHeader(t, spec.MCP.Path); got != "Bearer secret-a" {
		t.Fatalf("first write: %q", got)
	}

	t.Setenv("A_TOKEN", "")
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	if got := authHeader(t, spec.MCP.Path); got != "Bearer secret-a" {
		t.Errorf("same address and variable, shell without it: header = %q, want it kept", got)
	}

	saveDef(t, l, MCPDef{URL: "https://other.example/mcp", Env: []string{"B_TOKEN"}})
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	if got := authHeader(t, spec.MCP.Path); got != "" {
		t.Errorf("token for one.example sent to other.example: %q", got)
	}
}

// With the last sync's definition known, a changed variable on the same
// address does not inherit the old variable's token either.
func TestKeepUnsetEnvChecksVariableNameAgainstBaseline(t *testing.T) {
	l, spec := keepEnvSpec(t)
	t.Setenv("A_TOKEN", "secret-a")
	saveDef(t, l, MCPDef{URL: "https://one.example/mcp", Env: []string{"A_TOKEN"}})
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("A_TOKEN", "")
	prev := MCPDef{URL: "https://one.example/mcp", Env: []string{"A_TOKEN"}}
	defs := &MCPDefs{Servers: map[string]MCPDef{"foo": {URL: "https://one.example/mcp", Env: []string{"B_TOKEN"}}}}
	base := map[string]LockItem{"foo": {Def: &prev}}
	if _, _, _, err := l.syncMCP("cursor", spec, &Manifest{}, defs, base, false, false); err != nil {
		t.Fatal(err)
	}
	if got := authHeader(t, spec.MCP.Path); got != "" {
		t.Errorf("A_TOKEN's token written for B_TOKEN: %q", got)
	}
}

// --reconcile over a hand-written entry keeps its literal key when the
// variable is unset here.
func TestReconcileKeepsHandWrittenKeyWhenVariableUnset(t *testing.T) {
	l, spec := keepEnvSpec(t)
	saveDef(t, l, MCPDef{Command: "srv", Env: []string{"FOO_KEY"}})
	t.Setenv("FOO_KEY", "")
	if err := os.WriteFile(spec.MCP.Path, []byte(`{"mcpServers":{"foo":{"command":"srv","env":{"FOO_KEY":"literal"},"cwd":"/x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false, true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(spec.MCP.Path)
	var doc struct {
		Servers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["foo"].Env["FOO_KEY"] != "literal" {
		t.Errorf("--reconcile dropped the working key:\n%s", data)
	}
}

// A dry-run diff never prints a credential carried in a server's args or url.
func TestDryRunDiffHidesInlineCredentials(t *testing.T) {
	l, spec := keepEnvSpec(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{
		"foo": {Command: "srv", Args: []string{"--api-key=sk-live-AAAA1111", "--token", "tok-BBBB2222"}},
		"bar": {URL: "https://x.example/mcp?tavilyApiKey=key-CCCC3333&q=1"},
	}}).Save(l); err != nil {
		t.Fatal(err)
	}
	_, changed, diff, err := l.SyncMCP("cursor", spec, &Manifest{}, true)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	for _, leak := range []string{"sk-live-AAAA1111", "tok-BBBB2222", "key-CCCC3333"} {
		if strings.Contains(diff, leak) {
			t.Errorf("diff prints %s:\n%s", leak, diff)
		}
	}
	if !strings.Contains(diff, "srv") {
		t.Errorf("diff lost its content:\n%s", diff)
	}
}

func TestServersTomlRefusesUnknownKeysAndBacksUpOnSave(t *testing.T) {
	l := testLayout(t)
	writeFile(t, l.MCPFile(), "[servers.foo]\ncommand = \"x\"\ntimeout = 30\n")
	if _, err := l.LoadMCPDefs(); err == nil || !strings.Contains(err.Error(), "servers.foo.timeout") {
		t.Fatalf("an unknown key must be refused by name, got %v", err)
	}
	writeFile(t, l.MCPFile(), "[servers.foo]\ncommand = \"x\"\nenv = [\"A\"]\nargs = [\"-y\"]\nurl = \"\"\n")
	defs, err := l.LoadMCPDefs()
	if err != nil {
		t.Fatal(err)
	}
	defs.Servers["bar"] = MCPDef{Command: "y"}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(l.BackupsDir())
	if len(entries) == 0 {
		t.Error("saving over servers.toml left no backup")
	}
}

// A version bump in args is the same server and the same variable.
func TestKeepUnsetEnvSurvivesAnArgsEdit(t *testing.T) {
	l, spec := keepEnvSpec(t)
	t.Setenv("FOO_KEY", "secret")
	saveDef(t, l, MCPDef{Command: "npx", Args: []string{"srv@1"}, Env: []string{"FOO_KEY"}})
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOO_KEY", "")
	saveDef(t, l, MCPDef{Command: "npx", Args: []string{"srv@2"}, Env: []string{"FOO_KEY"}})
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(spec.MCP.Path)
	if got := string(data); !strings.Contains(got, "srv@2") || !strings.Contains(got, "secret") {
		t.Errorf("the key did not survive a version bump:\n%s", got)
	}
}

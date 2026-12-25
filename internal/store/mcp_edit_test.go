// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// The store keeps variable names and reads values from the shell at sync time.
// Accepting a value here would write a secret into a file that gets exported,
// shared and committed — so it is refused with the reason spelled out.
func TestParseEnvNamesRefusesValues(t *testing.T) {
	_, err := ParseEnvNames("TAVILY_API_KEY=sk-secret")
	if err == nil {
		t.Fatal("a NAME=value pair was accepted")
	}
	if !strings.Contains(err.Error(), "TAVILY_API_KEY") {
		t.Errorf("error = %v, want it to name the variable", err)
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("the error echoed the secret: %v", err)
	}
	if !strings.Contains(err.Error(), "shell") {
		t.Errorf("error = %v, want it to say where the value should live", err)
	}
}

func TestParseEnvNamesAcceptsLists(t *testing.T) {
	got, err := ParseEnvNames("A_KEY, B_KEY  C_KEY")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "A_KEY,B_KEY,C_KEY" {
		t.Errorf("got %v", got)
	}
	if _, err := ParseEnvNames("not-a-name"); err == nil {
		t.Error("a hyphenated non-variable was accepted")
	}
}

func TestValidateMCPDef(t *testing.T) {
	for name, tc := range map[string]struct {
		name string
		def  MCPDef
		ok   bool
	}{
		"command":       {"tavily", MCPDef{Command: "npx"}, true},
		"url":           {"ctx7", MCPDef{URL: "https://example.invalid/mcp"}, true},
		"both":          {"x", MCPDef{Command: "npx", URL: "https://x"}, false},
		"neither":       {"x", MCPDef{}, false},
		"bad name":      {"Has Space", MCPDef{Command: "npx"}, false},
		"traversal":     {"..", MCPDef{Command: "npx"}, false},
		"slash in name": {"a/b", MCPDef{Command: "npx"}, false},
		"bad env":       {"x", MCPDef{Command: "npx", Env: []string{"not-a-name"}}, false},
	} {
		err := ValidateMCPDef(tc.name, tc.def)
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSplitArgs(t *testing.T) {
	for in, want := range map[string]string{
		`-y tavily-mcp`:          "-y|tavily-mcp",
		`--flag "two words" end`: "--flag|two words|end",
		``:                       "",
		`  spaced   out  `:       "spaced|out",
	} {
		got, err := SplitArgs(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q → %v, want %q", in, got, want)
		}
	}
	if _, err := SplitArgs(`"unbalanced`); err == nil {
		t.Error("an unbalanced quote was accepted")
	}
}

func TestSetAndRemove(t *testing.T) {
	d := &MCPDefs{}
	if err := d.Set("tavily", MCPDef{Command: "npx", Env: []string{"TAVILY_API_KEY"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Get("tavily"); !ok {
		t.Fatal("Set did not store the server")
	}
	if err := d.Set("bad name", MCPDef{Command: "x"}); err == nil {
		t.Error("Set accepted an unusable name")
	}
	if !d.Remove("tavily") {
		t.Error("Remove reported nothing removed")
	}
	if d.Remove("tavily") {
		t.Error("removing a missing server reported success")
	}
}

// Removing the last server must still remove swrm's entries: an empty set is not a reason to skip the write.
func TestSyncMCPRemovesManagedEntriesWhenTheLastServerGoes(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{}
	if err := defs.Set("tavily", MCPDef{Command: "npx", Args: []string{"-y", "tavily-mcp"}}); err != nil {
		t.Fatal(err)
	}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}

	targets := jsonMCPTargets(t)
	m := &Manifest{}

	if _, changed, _, err := l.SyncMCP("claude", targets, m, false); err != nil || !changed {
		t.Fatalf("first sync: changed=%v err=%v", changed, err)
	}
	if body := readFile(t, targets.MCP.Path); !strings.Contains(body, "tavily") {
		t.Fatalf("the server was not materialized:\n%s", body)
	}

	// Now remove it and sync again.
	defs.Remove("tavily")
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	if _, changed, _, err := l.SyncMCP("claude", targets, m, false); err != nil {
		t.Fatalf("second sync: %v", err)
	} else if !changed {
		t.Error("removing the last server reported no change")
	}
	if body := readFile(t, targets.MCP.Path); strings.Contains(body, "tavily") {
		t.Errorf("the managed entry survived the server's removal:\n%s", body)
	}
}

// A hand-written entry must survive the same pass — swrm only owns what it
// marked.
func TestSyncMCPLeavesForeignEntriesAloneWhenEmptying(t *testing.T) {
	l := testLayout(t)
	targets := jsonMCPTargets(t)
	if err := os.WriteFile(targets.MCP.Path,
		[]byte(`{"mcpServers":{"mine":{"command":"my-server"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	defs := &MCPDefs{}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := l.SyncMCP("claude", targets, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	body := readFile(t, targets.MCP.Path)
	if !strings.Contains(body, "my-server") {
		t.Errorf("a hand-written entry was removed by an empty canonical set:\n%s", body)
	}
}

// jsonMCPTargets is a JSON-format MCP target in a scratch directory.
func jsonMCPTargets(t *testing.T) adapter.ConfigTargets {
	t.Helper()
	return adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path:       filepath.Join(t.TempDir(), "mcp.json"),
		Format:     adapter.MCPJSONServers,
		ServersKey: "mcpServers",
	}}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

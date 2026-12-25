// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func hasNote(rep SyncReport, parts ...string) bool {
	return slices.ContainsFunc(rep.Notes, func(n string) bool {
		for _, p := range parts {
			if !strings.Contains(n, p) {
				return false
			}
		}
		return true
	})
}

func TestOwnedEntryWithUnmodelledKeyStaysAsTheUserLeftIt(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(func(s map[string]any) { s["x"].(map[string]any)["timeout"] = 30 })

	rep := w.sync(SyncOptions{})
	if !hasNote(rep, "claude", "x", "can't model") {
		t.Errorf("no note: %q", rep.Notes)
	}
	data, _ := os.ReadFile(w.claude)
	if !strings.Contains(string(data), `"timeout":30`) {
		t.Fatalf("timeout was reverted:\n%s", data)
	}
	if got := w.store()["x"]; !slices.Equal(got.Args, []string{"1"}) {
		t.Fatalf("store changed: %+v", got)
	}
	w.editClaude(setArgs("x", "9"))
	w.sync(SyncOptions{})
	if got := w.store()["x"]; !slices.Equal(got.Args, []string{"1"}) {
		t.Fatalf("an entry swrm no longer owns was pulled back: %+v", got)
	}
}

func TestOwnedClaudeEntryWithLiteralEnvOrDisabledIsLeftAlone(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){
		"literal env": func(e map[string]any) { e["env"] = map[string]any{"KEY": "secret"} },
		"disabled":    func(e map[string]any) { e["disabled"] = true },
		"sse":         func(e map[string]any) { e["type"] = "sse" },
		"header":      func(e map[string]any) { e["headers"] = map[string]any{"X-A": "b"} },
	} {
		t.Run(name, func(t *testing.T) {
			w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Env: []string{"KEY"}}})
			w.editClaude(func(s map[string]any) { edit(s["x"].(map[string]any)) })
			before, _ := os.ReadFile(w.claude)
			rep := w.sync(SyncOptions{})
			after, _ := os.ReadFile(w.claude)
			if string(before) != string(after) {
				t.Fatalf("file rewritten:\n%s\n---\n%s", before, after)
			}
			if !hasNote(rep, "x", "can't model") {
				t.Errorf("no note: %q", rep.Notes)
			}
		})
	}
}

func TestRenamingTheOnlyServerAdoptsTheNewNameAndDropsTheOld(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(func(s map[string]any) {
		e := s["x"].(map[string]any)
		delete(e, "_swrm_managed")
		delete(s, "x")
		s["y"] = e
	})

	w.sync(SyncOptions{})
	got := w.store()
	if _, ok := got["x"]; ok || got["y"].Command != "run" || len(got) != 1 {
		t.Fatalf("store = %+v, want only y", got)
	}
	if strings.Contains(w.codexText(), `mcp_servers."x"`) || !strings.Contains(w.codexText(), `mcp_servers."y"`) {
		t.Fatalf("codex not renamed:\n%s", w.codexText())
	}
	if again := w.sync(SyncOptions{}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

func TestDiscoverDoesNotAdoptServerNamesTheStoreRejects(t *testing.T) {
	got := discoverMCPFile(t, adapter.MCPJSONServers, "mcpServers", `{"mcpServers": {
	  "My Server": {"command": "a"},
	  "../up":     {"command": "b"},
	  "fine":      {"command": "c"}
	}}`)
	for _, it := range got {
		if (it.Name == "fine") != (it.Skip == "") {
			t.Errorf("%s: Skip = %q", it.Name, it.Skip)
		}
	}
	if len(got) != 3 {
		t.Errorf("discovered %v", names(got))
	}
}

func TestSameServerDefinedDifferentlyInTwoCLIsIsNoted(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	claude := adapter.MCPConfigSpec{Path: filepath.Join(dir, "claude.json"), Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"}
	cursor := adapter.MCPConfigSpec{Path: filepath.Join(dir, "cursor.json"), Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}
	_ = os.WriteFile(claude.Path, []byte(`{"mcpServers":{"s":{"command":"one"},"t":{"command":"same"}}}`), 0o600)
	_ = os.WriteFile(cursor.Path, []byte(`{"mcpServers":{"s":{"command":"two"},"t":{"command":"same"}}}`), 0o600)
	reg := syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{MCP: claude}},
		syncStub{id: "cursor", t: adapter.ConfigTargets{MCP: cursor}},
	)
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil || len(rep.Errs) > 0 {
		t.Fatalf("sync: %v %v", err, rep.Errs)
	}
	if !hasNote(rep, "s differs in cursor", "kept claude's") {
		t.Errorf("no note for s: %q", rep.Notes)
	}
	if hasNote(rep, "t differs") {
		t.Errorf("identical definitions were reported: %q", rep.Notes)
	}
	if defs, _ := l.LoadMCPDefs(); defs.Servers["s"].Command != "one" {
		t.Errorf("store = %+v", defs.Servers["s"])
	}
}

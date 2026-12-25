// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"strings"
	"testing"
)

// A hand-edited owned entry is the user's: a deletion pulled back from another CLI must not remove it.
func TestHandEditedEntryStaysWhenTheStoreDropsIt(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "go"}})
	w.editClaude(func(s map[string]any) { s["x"].(map[string]any)["timeout"] = 30 })
	w.sync(SyncOptions{})

	text := w.codexText()
	start := strings.Index(text, `[mcp_servers."x"]`)
	if start < 0 {
		start = strings.Index(text, `[mcp_servers.x]`)
	}
	end := strings.Index(text[start:], "\n\n")
	if err := os.WriteFile(w.codex, []byte(text[:start]+text[start+end+2:]), 0o644); err != nil {
		t.Fatal(err)
	}
	w.sync(SyncOptions{})
	if data, _ := os.ReadFile(w.claude); !strings.Contains(string(data), `"timeout"`) {
		t.Errorf("hand-edited claude entry x was deleted:\n%s", data)
	}
}

func TestHandEditedCodexBlockStaysWhenTheStoreDropsIt(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "go"}})
	text := w.codexText()
	header := `[mcp_servers."x"]` + "\n"
	if !strings.Contains(text, header) {
		header = "[mcp_servers.x]\n"
	}
	if err := os.WriteFile(w.codex, []byte(strings.Replace(text, header, header+"startup_timeout_sec = 5\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	w.sync(SyncOptions{})
	w.editClaude(func(s map[string]any) { delete(s, "x") })
	w.sync(SyncOptions{})
	if got := w.codexText(); !strings.Contains(got, "startup_timeout_sec = 5") {
		t.Errorf("hand-edited codex block x was deleted:\n%s", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestHandEditedServerKeepsItsBaseline(t *testing.T) {
	servers := func() map[string]MCPDef {
		return map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "go"}}
	}
	timeout := func(s map[string]any) { s["x"].(map[string]any)["timeout"] = 30 }

	t.Run("a later edit is pulled", func(t *testing.T) {
		w := newTwoWay(t, servers())
		w.editClaude(timeout)
		w.sync(SyncOptions{})
		w.editClaude(func(s map[string]any) {
			delete(s["x"].(map[string]any), "timeout")
			s["x"].(map[string]any)["args"] = []any{"2"}
		})
		w.dryThenReal()
		if got := w.store()["x"].Args; !slices.Equal(got, []string{"2"}) {
			t.Errorf("edit reverted: %q", got)
		}
	})
	t.Run("a deletion is pulled", func(t *testing.T) {
		w := newTwoWay(t, servers())
		w.editClaude(timeout)
		w.sync(SyncOptions{})
		w.editClaude(func(s map[string]any) { delete(s, "x") })
		w.dryThenReal()
		if _, ok := w.store()["x"]; ok {
			t.Error("deletion reverted")
		}
	})
	t.Run("a store edit meanwhile wins, and does not block other CLIs", func(t *testing.T) {
		w := newTwoWay(t, servers())
		w.editClaude(timeout)
		w.sync(SyncOptions{})
		w.editCodex(`args = ["1"]`, `args = ["3"]`)
		w.sync(SyncOptions{})
		w.editCodex(`args = ["3"]`, `args = ["4"]`)
		w.sync(SyncOptions{})
		if got := w.store()["x"].Args; !slices.Equal(got, []string{"4"}) {
			t.Fatalf("codex edit blocked: %q", got)
		}
		w.editClaude(func(s map[string]any) {
			delete(s["x"].(map[string]any), "timeout")
			s["x"].(map[string]any)["args"] = []any{"2"}
		})
		rep := w.sync(SyncOptions{})
		if got := w.store()["x"].Args; !slices.Equal(got, []string{"4"}) || !hasNote(rep, "x", "kept the store's version") {
			t.Errorf("store = %q, notes %q", got, rep.Notes)
		}
	})
}

func TestServerRenamedToAnUnusableNameIsHeld(t *testing.T) {
	for _, cli := range []string{"claude", "codex"} {
		t.Run(cli, func(t *testing.T) {
			w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "go"}})
			if cli == "claude" {
				w.editClaude(func(s map[string]any) { s["My Server"] = s["x"]; delete(s, "x") })
			} else {
				w.editCodex(`[mcp_servers."x"]`, `[mcp_servers."My Server"]`)
			}
			for range 2 {
				rep := w.dryThenReal()
				got := w.store()
				if _, bad := got["My Server"]; bad || got["x"].Command != "run" || len(got) != 2 {
					t.Fatalf("store = %v", got)
				}
				if !hasNote(rep, "My Server", "not a usable server name") {
					t.Errorf("no note: %q", rep.Notes)
				}
			}
			claude, _ := os.ReadFile(w.claude)
			if text := map[string]string{"claude": string(claude), "codex": w.codexText()}[cli]; !strings.Contains(text, "My Server") {
				t.Errorf("the user's entry was removed:\n%s", text)
			}
		})
	}
}

func TestTwoServersAreNotAFalseReset(t *testing.T) {
	two := func() map[string]MCPDef { return map[string]MCPDef{"x": {Command: "run"}, "y": {Command: "go"}} }
	t.Run("the other one is edited by hand", func(t *testing.T) {
		w := newTwoWay(t, two())
		w.editClaude(func(s map[string]any) { delete(s, "x"); s["y"].(map[string]any)["timeout"] = 5 })
		w.dryThenReal()
		if got := w.store(); len(got) != 1 || got["y"].Command != "go" {
			t.Errorf("store = %v, want only y", got)
		}
	})
	t.Run("the other one is renamed", func(t *testing.T) {
		w := newTwoWay(t, two())
		w.editClaude(func(s map[string]any) { delete(s, "x"); s["z"] = s["y"]; delete(s, "y") })
		w.dryThenReal()
		if got := w.store(); len(got) != 1 || got["z"].Command != "go" {
			t.Errorf("store = %v, want only z", got)
		}
	})
	t.Run("a new config with one server of its own is a reset", func(t *testing.T) {
		w := newTwoWay(t, two())
		w.editClaude(func(s map[string]any) { clear(s); s["own"] = map[string]any{"type": "stdio", "command": "own"} })
		w.dryThenReal()
		if got := w.store(); len(got) != 3 {
			t.Errorf("store = %v, want x, y and own", got)
		}
	})
}

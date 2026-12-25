// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

func (w *twoWay) codexServer(name string) map[string]any {
	w.t.Helper()
	var doc map[string]any
	if err := toml.Unmarshal([]byte(w.codexText()), &doc); err != nil {
		w.t.Fatalf("not valid TOML: %v\n%s", err, w.codexText())
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	server, _ := servers[name].(map[string]any)
	return server
}

// Codex refuses to start on a sub-table whose server is gone ("invalid transport").
func TestCodexUserSubTableOutsideTheBlockKeepsTheServer(t *testing.T) {
	for _, oneWay := range []bool{false, true} {
		w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "why"}})
		sub := "\n[mcp_servers.x.env] # mine\nDEBUG = \"1\"\n\n[mcp_servers.x.tools.search]\napproval_mode = \"approve\"\n"
		writeFile(t, w.codex, w.codexText()+sub)

		dry := w.sync(SyncOptions{DryRun: true, OneWay: oneWay})
		rep := w.sync(SyncOptions{OneWay: oneWay})
		if dry.Changed() || rep.Changed() {
			t.Errorf("one_way=%v: a user's sub-table is not a change: dry %q real %q", oneWay, dry.Lines, rep.Lines)
		}
		x := w.codexServer("x")
		if x["command"] != "run" || x["env"] == nil || x["tools"] == nil || !strings.Contains(w.codexText(), sub) {
			t.Fatalf("one_way=%v: want one complete server and the sub-tables verbatim:\n%s", oneWay, w.codexText())
		}
		if len(w.store()["x"].Env) != 0 {
			t.Errorf("the sub-table's env reached the store: %+v", w.store()["x"])
		}
		if clash, err := w.l.ForeignMCPNames(w.codexSpec()); err != nil || clash["x"] {
			t.Errorf("doctor would call x a name clash: %v %v", clash, err)
		}

		// A store edit still reaches the server in the block.
		defs, _ := w.l.LoadMCPDefs()
		defs.Servers["x"] = MCPDef{Command: "run2"}
		if err := defs.Save(w.l); err != nil {
			t.Fatal(err)
		}
		w.sync(SyncOptions{OneWay: oneWay})
		if x := w.codexServer("x"); x["command"] != "run2" || x["env"] == nil {
			t.Errorf("one_way=%v: store edit did not reach codex:\n%s", oneWay, w.codexText())
		}
		if again := w.sync(SyncOptions{OneWay: oneWay}); again.Changed() {
			t.Errorf("second sync changed: %q", again.Lines)
		}
	}
}

// A sub-table goes with its server, as with `codex mcp remove`.
func TestCodexSubTableGoesWithTheServerRemovedFromTheStore(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}, "y": {Command: "why"}})
	writeFile(t, w.codex, w.codexText()+"\n[mcp_servers.x.env]\nDEBUG = \"1\"\n\n[tui]\ntheme = \"dark\"\n")
	w.sync(SyncOptions{})
	defs, _ := w.l.LoadMCPDefs()
	delete(defs.Servers, "x")
	if err := defs.Save(w.l); err != nil {
		t.Fatal(err)
	}
	dry := w.sync(SyncOptions{DryRun: true})
	rep := w.sync(SyncOptions{})
	if w.codexServer("x") != nil || w.codexServer("y")["command"] != "why" || !strings.Contains(w.codexText(), "[tui]") {
		t.Fatalf("codex config:\n%s", w.codexText())
	}
	for _, r := range []SyncReport{dry, rep} {
		if !strings.Contains(strings.Join(r.Notes, "\n"), "[mcp_servers.x.env]") {
			t.Errorf("no Note names the removed sub-table: %q", r.Notes)
		}
	}
	if !backedUp(t, w.l, "config.toml") {
		t.Error("config.toml was not backed up")
	}
	if again := w.sync(SyncOptions{}); again.Changed() || strings.Contains(strings.Join(again.Notes, "\n"), "mcp_servers.x") {
		t.Errorf("second sync: %q %q", again.Lines, again.Notes)
	}
}

// TOML does not let the block add to a table defined outside it.
func TestCodexForeignServerNames(t *testing.T) {
	for in, foreign := range map[string]bool{
		"[mcp_servers.x]\ncommand = \"c\"\n[mcp_servers.x.env]\nA = \"1\"\n": true,
		"[mcp_servers.x]\nurl = \"https://x\"\n":                             true,
		"mcp_servers.x.command = \"c\"\n":                                    true,
		"[mcp_servers]\nx = { command = \"c\" }\n":                           true,
		"[mcp_servers.x.env]\nA = \"1\"\n":                                   false,
		"[mcp_servers.\"x\".tools.\"a b\"]\nm = 1\n":                         false,
	} {
		got, err := foreignTOMLNames(in, "mcp_servers")
		if err != nil || got["x"] != foreign {
			t.Errorf("%q: foreign = %v, err = %v, want %v", in, got, err, foreign)
		}
	}
}

const addedInsideBlock = "[mcp_servers.added]\ncommand = \"npx\"\nargs = [\"-y\", \"added\"] # by codex\n"

// `codex mcp add` puts its table after the last one, inside swrm's block.
func TestCodexTableAddedInsideTheBlockUnderOneWayMovesOut(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}, "old": {Command: "old"}})
	writeFile(t, w.codex, strings.Replace(w.codexText(), TOMLMarkers.End, addedInsideBlock+TOMLMarkers.End, 1))
	// Gone from the store but in the baseline: swrm's own, so it is removed.
	defs, _ := w.l.LoadMCPDefs()
	delete(defs.Servers, "old")
	if err := defs.Save(w.l); err != nil {
		t.Fatal(err)
	}

	dry := w.sync(SyncOptions{OneWay: true, DryRun: true})
	rep := w.sync(SyncOptions{OneWay: true})
	if strings.Join(dry.Lines, "\n") != strings.Join(rep.Lines, "\n") {
		t.Errorf("dry run %q, real run %q", dry.Lines, rep.Lines)
	}
	if note := strings.Join(rep.Notes, "\n"); !strings.Contains(note, "[mcp_servers.added]") {
		t.Errorf("no Note: %q", rep.Notes)
	}
	w.wantMovedOut()
	if w.codexServer("old") != nil {
		t.Error("a server removed from the store stayed")
	}
	if _, ok := w.store()["added"]; ok {
		t.Error("one_way adopted it")
	}
	if again := w.sync(SyncOptions{OneWay: true}); again.Changed() {
		t.Errorf("second sync changed: %q", again.Lines)
	}
}

func TestCodexTableInTheBlockWithoutABaselineMovesOut(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}})
	writeFile(t, w.codex, strings.Replace(w.codexText(), TOMLMarkers.End, addedInsideBlock+TOMLMarkers.End, 1))
	if err := os.Remove(w.l.LockPath()); err != nil {
		t.Fatal(err)
	}
	rep := w.sync(SyncOptions{})
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "[mcp_servers.added]") {
		t.Errorf("no Note: %q", rep.Notes)
	}
	w.wantMovedOut()
	w.sync(SyncOptions{}) // the next two-way sync adopts it, as any table of the user's
	if w.store()["added"].Command != "npx" {
		t.Errorf("store = %+v", w.store())
	}
}

func TestCodexTableAddedInsideTheBlockIsStillAdoptedTwoWay(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}})
	writeFile(t, w.codex, strings.Replace(w.codexText(), TOMLMarkers.End, addedInsideBlock+TOMLMarkers.End, 1))
	rep := w.sync(SyncOptions{})
	if w.store()["added"].Command != "npx" || strings.Contains(strings.Join(rep.Notes, "\n"), "added") {
		t.Errorf("store = %+v notes = %q", w.store(), rep.Notes)
	}
	block, _ := ExtractBlock(w.codexText(), TOMLMarkers)
	if !strings.Contains(block, `[mcp_servers."added"]`) {
		t.Errorf("not in the block:\n%s", w.codexText())
	}
}

func (w *twoWay) wantMovedOut() {
	w.t.Helper()
	block, _ := ExtractBlock(w.codexText(), TOMLMarkers)
	if strings.Contains(block, "added") || !strings.Contains(stripBlock(w.codexText(), TOMLMarkers), strings.TrimSpace(addedInsideBlock)) {
		w.t.Errorf("not moved out verbatim:\n%s", w.codexText())
	}
	if w.codexServer("added")["command"] != "npx" || w.codexServer("x")["command"] != "run" {
		w.t.Errorf("servers lost:\n%s", w.codexText())
	}
}

func (w *twoWay) codexSpec() adapter.MCPConfigSpec {
	return adapter.MCPConfigSpec{Path: w.codex, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}
}

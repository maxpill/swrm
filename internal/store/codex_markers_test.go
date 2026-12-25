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

const codexUserTables = `
[mcp_servers.user]
command = "usercmd"
startup_timeout_sec = 20

[tui]
theme = "dark"
`

var markerServers = map[string]MCPDef{
	"a": {Command: "acmd", Args: []string{"x"}},
	"b": {Command: "bcmd", Env: []string{"B_KEY"}},
}

// What codex 0.179 does to swrm's block: the comment in front of a table goes with it.
var (
	codexRemovesA = func(w *twoWay) { w.cutCodex(TOMLMarkers.Start, `[mcp_servers."b"]`, "") }
	codexAddsA    = func(w *twoWay) {
		w.cutCodex(TOMLMarkers.Start, `[mcp_servers."b"]`, "[mcp_servers.\"a\"]\ncommand = \"newcmd\"\n\n")
	}
	codexRemovesUser = func(w *twoWay) { w.cutCodex(TOMLMarkers.End, "[tui]", "\n") }
	codexRemovesB    = func(w *twoWay) { w.cutCodex(`[mcp_servers."b"]`, TOMLMarkers.End, "") }
)

// cutCodex replaces everything from the first from up to the next to.
func (w *twoWay) cutCodex(from, to, with string) {
	w.t.Helper()
	text := w.codexText()
	i := strings.Index(text, from)
	if i < 0 {
		w.t.Fatalf("no %q in:\n%s", from, text)
	}
	j := strings.Index(text[i:], to)
	if j < 0 {
		w.t.Fatalf("no %q after %q in:\n%s", to, from, text)
	}
	writeFile(w.t, w.codex, text[:i]+with+text[i+j:])
}

func newMarkers(t *testing.T) *twoWay {
	t.Helper()
	w := newTwoWay(t, map[string]MCPDef{"a": markerServers["a"], "b": markerServers["b"]})
	writeFile(t, w.codex, w.codexText()+codexUserTables)
	if rep := w.sync(SyncOptions{}); rep.Changed() {
		t.Fatalf("the user's own tables are not a change: %q", rep.Lines)
	}
	return w
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// wantCodex checks one block holding exactly servers, the user's text around it, and a settled next sync.
func (w *twoWay) wantCodex(outside string, servers ...string) {
	w.t.Helper()
	text := w.codexText()
	if strings.Count(text, TOMLMarkers.Start) != 1 || strings.Count(text, TOMLMarkers.End) != 1 || BrokenBlock(text, TOMLMarkers) {
		w.t.Fatalf("want one whole block:\n%s", text)
	}
	block, _ := ExtractBlock(text, TOMLMarkers)
	got, err := parseTOMLServers(block)
	if err != nil {
		w.t.Fatal(err)
	}
	names := make([]string, 0, len(got))
	for n := range got {
		names = append(names, n)
	}
	slices.Sort(names)
	if !slices.Equal(names, servers) {
		w.t.Errorf("block holds %v, want %v:\n%s", names, servers, text)
	}
	if rest := stripBlock(text, TOMLMarkers); squeeze(rest) != squeeze(outside) {
		w.t.Errorf("outside the block:\n%s\nwant:\n%s", rest, outside)
	}
	again := w.sync(SyncOptions{})
	if again.Changed() || hasLine(again.Notes, "marker") || w.codexText() != text {
		w.t.Errorf("next sync is not a no-op: lines %q notes %q\n%s", again.Lines, again.Notes, w.codexText())
	}
}

// dryThenReal runs both and fails when the dry run promises something else.
func (w *twoWay) dryThenReal() SyncReport {
	w.t.Helper()
	before := w.codexText()
	dry := w.sync(SyncOptions{DryRun: true})
	if w.codexText() != before {
		w.t.Fatal("the dry run wrote config.toml")
	}
	rep := w.sync(SyncOptions{})
	if normDry(dry.Lines) != stripBackups(rep.Lines) {
		w.t.Errorf("dry run and real run disagree:\ndry:  %s\nreal: %s", normDry(dry.Lines), stripBackups(rep.Lines))
	}
	if normDry(dry.Notes) != stripBackups(rep.Notes) {
		w.t.Errorf("notes disagree:\ndry:  %s\nreal: %s", normDry(dry.Notes), stripBackups(rep.Notes))
	}
	return rep
}

// `codex mcp add|remove` can delete one of the two markers; the sync must still reach the store.
func TestCodexMCPEditsThatDropAMarkerReachTheStore(t *testing.T) {
	user := `model = "x"` + codexUserTables
	for _, tc := range []struct {
		name    string
		edit    func(*twoWay)
		outside string
		left    []string
		lost    bool
	}{
		{"remove the first server", codexRemovesA, user, []string{"b"}, true},
		{"replace the first server", codexAddsA, user, []string{"a", "b"}, true},
		{"remove the user's server after the block", codexRemovesUser, "model = \"x\"\n[tui]\ntheme = \"dark\"\n", []string{"a", "b"}, true},
		{"remove the last server", codexRemovesB, user, []string{"a"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newMarkers(t)
			tc.edit(w)
			if lost := BrokenBlock(w.codexText(), TOMLMarkers); lost != tc.lost {
				t.Fatalf("fixture: marker lost = %v\n%s", lost, w.codexText())
			}

			rep := w.dryThenReal()
			if hasLine(rep.Notes, w.codex, "marker") != tc.lost {
				t.Errorf("notes: %q", rep.Notes)
			}
			want := map[string]MCPDef{}
			for _, name := range tc.left {
				want[name] = markerServers[name]
			}
			if tc.name == "replace the first server" {
				want["a"] = MCPDef{Command: "newcmd"}
			}
			got, claude := w.store(), claudeNames(w)
			if len(got) != len(want) || !slices.Equal(claude, tc.left) {
				t.Errorf("store = %+v, claude = %v, want %v", got, claude, tc.left)
			}
			for name, def := range want {
				if !defEqual(got[name], def) {
					t.Errorf("store %s = %+v, want %+v", name, got[name], def)
				}
			}
			w.wantCodex(tc.outside, tc.left...)
		})
	}
}

func claudeNames(w *twoWay) []string {
	var names []string
	w.editClaude(func(servers map[string]any) {
		for n := range servers {
			names = append(names, n)
		}
	})
	slices.Sort(names)
	return names
}

func TestLostMarkerKeepsTheOtherTwoWayRules(t *testing.T) {
	user := `model = "x"` + codexUserTables

	t.Run("every server gone is a reset", func(t *testing.T) {
		w := newMarkers(t)
		codexRemovesA(w)
		codexRemovesB(w)
		rep := w.dryThenReal()
		if len(w.store()) != 2 || !hasLine(rep.Notes, "reset") {
			t.Errorf("store = %v, notes = %q", w.store(), rep.Notes)
		}
		w.wantCodex(user, "a", "b")
	})
	t.Run("an edit elsewhere beats the deletion", func(t *testing.T) {
		w := newMarkers(t)
		codexRemovesA(w)
		w.editClaude(setArgs("a", "y"))
		w.dryThenReal()
		if got := w.store()["a"]; !slices.Equal(got.Args, []string{"y"}) {
			t.Errorf("store a = %+v", got)
		}
		w.wantCodex(user, "a", "b")
	})
	t.Run("a server edited by hand stays in the block as written", func(t *testing.T) {
		w := newMarkers(t)
		codexAddsA(w)
		edited := "[mcp_servers.\"b\"]\nstartup_timeout_sec = 30 # slow\ncommand = \"bcmd\"\n# why\n[mcp_servers.b.env]\nX = \"1\"\n"
		w.cutCodex(`[mcp_servers."b"]`, TOMLMarkers.End, edited)
		w.dryThenReal()
		if block, _ := ExtractBlock(w.codexText(), TOMLMarkers); !strings.HasSuffix(block, "\n\n"+strings.TrimSpace(edited)) {
			t.Errorf("block = %q", block)
		}
		if w.store()["a"].Command != "newcmd" || !defEqual(w.store()["b"], markerServers["b"]) {
			t.Errorf("store = %+v", w.store())
		}
		w.wantCodex(user, "a", "b")
	})
	t.Run("a hand-edited server goes back into the block untouched", func(t *testing.T) {
		w := newMarkers(t)
		own := "startup_timeout_sec = 30\n" + TOMLMarkers.End
		w.editCodex(TOMLMarkers.End, own)
		w.sync(SyncOptions{})
		codexRemovesA(w)
		w.dryThenReal()
		if !strings.Contains(w.codexText(), "[mcp_servers.\"b\"]\ncommand = \"bcmd\"\nenv_vars = [\"B_KEY\"]\nstartup_timeout_sec = 30\n") {
			t.Errorf("b changed:\n%s", w.codexText())
		}
		if _, has := w.store()["b"]; !has {
			t.Error("b left the store")
		}
	})
	t.Run("a server removed from the store meanwhile stays removed", func(t *testing.T) {
		w := newMarkers(t)
		if err := w.l.EditMCPDefs(context.Background(), func(d *MCPDefs) error { delete(d.Servers, "b"); return nil }); err != nil {
			t.Fatal(err)
		}
		codexAddsA(w)
		w.dryThenReal()
		if _, back := w.store()["b"]; back {
			t.Error("the removed server was adopted back from the broken block")
		}
		w.wantCodex(user, "a")
	})
	t.Run("one-way sync restores the store", func(t *testing.T) {
		w := newMarkers(t)
		codexRemovesA(w)
		w.sync(SyncOptions{OneWay: true})
		if len(w.store()) != 2 {
			t.Errorf("store = %v", w.store())
		}
		w.wantCodex(user, "a", "b")
	})
	t.Run("the user's comments and other tables keep their place", func(t *testing.T) {
		w := newMarkers(t)
		w.editCodex(TOMLMarkers.End, "[hooks.state.\"h\"]\ntrusted_hash = \"1\"\n"+TOMLMarkers.End+"\n\n# about mine")
		codexRemovesA(w)
		w.sync(SyncOptions{})
		w.wantCodex("model = \"x\"\n[hooks.state.\"h\"]\ntrusted_hash = \"1\"\n\n# about mine\n"+codexUserTables, "b")
	})
}

// Without a baseline nothing says which tables swrm wrote, so none is taken away.
func TestLostMarkerWithoutABaselineLeavesTheTablesToTheUser(t *testing.T) {
	w := newMarkers(t)
	codexAddsA(w)
	if err := os.Remove(w.l.LockPath()); err != nil {
		t.Fatal(err)
	}
	rep := w.dryThenReal()
	if !hasLine(rep.Notes, w.codex, "marker", "yours") {
		t.Errorf("notes = %q", rep.Notes)
	}
	if !strings.Contains(stripBlock(w.codexText(), TOMLMarkers), `command = "newcmd"`) {
		t.Errorf("the changed table is no longer the user's:\n%s", w.codexText())
	}
	if !defEqual(w.store()["a"], markerServers["a"]) || len(w.store()) != 2 {
		t.Errorf("store = %+v", w.store())
	}
	w.wantCodex("model = \"x\"\n[mcp_servers.\"a\"]\ncommand = \"newcmd\"\n"+codexUserTables, "b")
}

func TestCorruptCodexMarkersStayAnError(t *testing.T) {
	block := func(body string) string { return TOMLMarkers.Start + "\n" + body + TOMLMarkers.End + "\n" }
	for name, body := range map[string]string{
		"two starts":       TOMLMarkers.Start + "\n" + TOMLMarkers.Start + "\n[mcp_servers.b]\ncommand = \"bcmd\"\n",
		"two ends":         "[mcp_servers.b]\ncommand = \"bcmd\"\n" + TOMLMarkers.End + "\n" + TOMLMarkers.End + "\n",
		"two blocks":       block("") + block("[mcp_servers.b]\ncommand = \"bcmd\"\n"),
		"end before start": TOMLMarkers.End + "\n[mcp_servers.b]\ncommand = \"bcmd\"\n" + TOMLMarkers.Start + "\n",
		"unparsable":       TOMLMarkers.Start + "\n[mcp_servers.b\n",
		"inside a string":  "note = \"\"\"\n" + TOMLMarkers.End + "\n\"\"\"\n[mcp_servers.b]\ncommand = \"bcmd\"\n",
	} {
		w := newMarkers(t)
		writeFile(t, w.codex, body)
		rep, err := w.l.Sync(context.Background(), SyncOptions{Registry: w.reg})
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Errs) != 1 || w.codexText() != body {
			t.Errorf("%s: errs %v, file:\n%s", name, rep.Errs, w.codexText())
		}
		if len(w.store()) != 2 {
			t.Errorf("%s: store = %v", name, w.store())
		}
	}
}

type codexHomeStub struct{ syncStub }

func codexHomeTargets(home string) adapter.ConfigTargets {
	return adapter.ConfigTargets{
		RulesFile: filepath.Join(home, "AGENTS.md"),
		MCP:       adapter.MCPConfigSpec{Path: filepath.Join(home, "config.toml"), Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"},
	}
}

func (c codexHomeStub) ForHome(home string) adapter.Adapter {
	return syncStub{id: c.id, t: codexHomeTargets(home)}
}

// A profile's baseline is keyed by its own file.
func TestLostMarkerInACodexProfileHome(t *testing.T) {
	l := testLayout(t)
	if err := (&MCPDefs{Servers: map[string]MCPDef{"a": markerServers["a"], "b": markerServers["b"]}}).Save(l); err != nil {
		t.Fatal(err)
	}
	def, work := t.TempDir(), t.TempDir()
	reg := syncRegistry(t, codexHomeStub{syncStub{id: "codex", t: codexHomeTargets(def)}})
	sync := func() SyncReport {
		t.Helper()
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg, Homes: func() ([]ProfileHome, error) {
			return []ProfileHome{{CLI: "codex", Name: "work", Home: work}}, nil
		}})
		if err != nil || len(rep.Errs) > 0 {
			t.Fatal(err, rep.Errs)
		}
		return rep
	}
	sync()
	cfg := filepath.Join(work, "config.toml")
	text := read(t, cfg)
	writeFile(t, cfg, text[strings.Index(text, `[mcp_servers."b"]`):])

	rep := sync()
	if !hasLine(rep.Notes, "codex@work", cfg, "marker") {
		t.Errorf("notes = %q", rep.Notes)
	}
	for _, home := range []string{def, work} {
		got := read(t, filepath.Join(home, "config.toml"))
		if strings.Contains(got, "acmd") || strings.Count(got, "bcmd") != 1 || strings.Count(got, TOMLMarkers.Start) != 1 || strings.Count(got, TOMLMarkers.End) != 1 {
			t.Errorf("%s:\n%s", home, got)
		}
	}
	if again := sync(); again.Changed() {
		t.Errorf("second sync: %q", again.Lines)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

type twoWay struct {
	t      *testing.T
	l      Layout
	reg    adapter.Registry
	claude string // claude-shaped JSON
	codex  string // codex TOML
	skillA string
	skillB string
}

func newTwoWay(t *testing.T, servers map[string]MCPDef, skills ...string) *twoWay {
	t.Helper()
	l := testLayout(t)
	dir := t.TempDir()
	w := &twoWay{
		t: t, l: l,
		claude: filepath.Join(dir, "claude.json"),
		codex:  filepath.Join(dir, "config.toml"),
		skillA: filepath.Join(dir, "a-skills"),
		skillB: filepath.Join(dir, "b-skills"),
	}
	defs := &MCPDefs{Servers: servers}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	for _, s := range skills {
		addSkill(t, l, s)
	}
	_ = os.WriteFile(w.codex, []byte("model = \"x\"\n"), 0o644)
	w.reg = syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{
			SkillsDir: w.skillA,
			MCP:       adapter.MCPConfigSpec{Path: w.claude, Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"},
		}},
		syncStub{id: "codex", t: adapter.ConfigTargets{
			SkillsDir: w.skillB,
			MCP:       adapter.MCPConfigSpec{Path: w.codex, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"},
		}},
	)
	w.sync(SyncOptions{})
	return w
}

func (w *twoWay) sync(opts SyncOptions) SyncReport {
	w.t.Helper()
	opts.Registry = w.reg
	rep, err := w.l.Sync(context.Background(), opts)
	if err != nil || len(rep.Errs) > 0 {
		w.t.Fatalf("sync: %v %v", err, rep.Errs)
	}
	return rep
}

// editClaude rewrites the claude-shaped file's servers map in place.
func (w *twoWay) editClaude(fn func(servers map[string]any)) {
	w.t.Helper()
	data, err := os.ReadFile(w.claude)
	if err != nil {
		w.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		w.t.Fatal(err)
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	fn(servers)
	out, _ := json.Marshal(doc)
	if err := os.WriteFile(w.claude, out, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// editCodex replaces one line of the codex managed block.
func (w *twoWay) editCodex(old, repl string) {
	w.t.Helper()
	data, _ := os.ReadFile(w.codex)
	if !strings.Contains(string(data), old) {
		w.t.Fatalf("codex config has no %q:\n%s", old, data)
	}
	_ = os.WriteFile(w.codex, []byte(strings.Replace(string(data), old, repl, 1)), 0o644)
}

func (w *twoWay) store() map[string]MCPDef {
	w.t.Helper()
	defs, err := w.l.LoadMCPDefs()
	if err != nil {
		w.t.Fatal(err)
	}
	return defs.Servers
}

func (w *twoWay) codexText() string {
	data, _ := os.ReadFile(w.codex)
	return string(data)
}

func setArgs(name string, args ...any) func(map[string]any) {
	return func(servers map[string]any) {
		servers[name].(map[string]any)["args"] = args
	}
}

func TestTwoWayEditInOneCLIReachesStoreAndOthers(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}, Env: []string{"KEY"}}})
	w.editClaude(setArgs("x", "2"))

	rep := w.sync(SyncOptions{})
	got := w.store()["x"]
	if !slices.Equal(got.Args, []string{"2"}) || !slices.Equal(got.Env, []string{"KEY"}) || got.Command != "run" {
		t.Fatalf("store = %+v, want args [2] with env and command kept", got)
	}
	if !strings.Contains(w.codexText(), `args = ["2"]`) {
		t.Fatalf("codex did not get the edit:\n%s", w.codexText())
	}
	if !slices.ContainsFunc(rep.Lines, func(s string) bool { return strings.Contains(s, "edited ← claude") }) {
		t.Errorf("no report line for the pull: %q", rep.Lines)
	}
	if again := w.sync(SyncOptions{}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

func TestTwoWayEditInCodexBlockReachesClaude(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editCodex(`args = ["1"]`, `args = ["1", "--fast"]`)

	w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"1", "--fast"}) {
		t.Fatalf("store args = %q", got)
	}
	data, _ := os.ReadFile(w.claude)
	if !strings.Contains(string(data), `"--fast"`) {
		t.Fatalf("claude did not get the codex edit:\n%s", data)
	}
}

func TestTwoWayDeleteInOneCLIRemovesEverywhereWithBackup(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}, "y": {Command: "y"}})
	w.editClaude(func(s map[string]any) { delete(s, "x") })

	w.sync(SyncOptions{})
	if _, ok := w.store()["x"]; ok {
		t.Fatal("x still in the store")
	}
	if _, ok := w.store()["y"]; !ok {
		t.Fatal("y was removed too")
	}
	if strings.Contains(w.codexText(), `mcp_servers."x"`) {
		t.Fatalf("x still in codex:\n%s", w.codexText())
	}
	if !backedUp(t, w.l, "servers.toml") {
		t.Error("servers.toml was not backed up before the removal")
	}
}

// A renamed key keeps its _swrm_managed marker and is renamed everywhere, never read as a deletion plus an owned entry.
func TestTwoWayRenameInOneCLIRenamesEverywhere(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"alpha": {Command: "a"}, "beta": {Command: "b"}, "gamma": {Command: "c"}})
	w.editClaude(func(s map[string]any) {
		s["alpha2"] = s["alpha"]
		delete(s, "alpha")
	})

	rep := w.sync(SyncOptions{})
	store := w.store()
	if _, ok := store["alpha"]; ok {
		t.Error("alpha still in the store")
	}
	if got, ok := store["alpha2"]; !ok || got.Command != "a" {
		t.Fatalf("store = %v, want alpha2 with alpha's definition", store)
	}
	if len(store) != 3 {
		t.Errorf("store = %v, want alpha2, beta, gamma", store)
	}
	data, _ := os.ReadFile(w.claude)
	if !strings.Contains(string(data), `"alpha2"`) {
		t.Errorf("claude lost the renamed server:\n%s", data)
	}
	if codex := w.codexText(); !strings.Contains(codex, "alpha2") || strings.Contains(codex, `mcp_servers."alpha"`) || strings.Contains(codex, "mcp_servers.alpha]") {
		t.Errorf("codex did not follow the rename:\n%s", codex)
	}
	if !slices.ContainsFunc(rep.Lines, func(s string) bool { return strings.Contains(s, "alpha2") && strings.Contains(s, "added ← claude") }) {
		t.Errorf("no report line for the adoption: %q", rep.Lines)
	}
	if again := w.sync(SyncOptions{}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

func TestTwoWaySkillLinkDeletedInOneCLIIsRemoved(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{}, "foo", "bar")
	_ = os.Remove(filepath.Join(w.skillA, "foo"))

	w.sync(SyncOptions{})
	if _, err := os.Stat(w.l.SkillDir("foo")); !os.IsNotExist(err) {
		t.Fatal("foo still in the store")
	}
	if _, err := os.Lstat(filepath.Join(w.skillB, "foo")); !os.IsNotExist(err) {
		t.Fatal("foo still linked in the other CLI")
	}
	if _, err := os.Lstat(filepath.Join(w.skillB, "bar")); err != nil {
		t.Fatal("bar was unlinked too")
	}
	if !backedUp(t, w.l, "SKILL.md") {
		t.Error("the removed skill was not kept in backups")
	}
}

func TestTwoWayConflictingEditsKeepTheStore(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(setArgs("x", "claude"))
	w.editCodex(`args = ["1"]`, `args = ["codex"]`)

	rep := w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"1"}) {
		t.Fatalf("store args = %q, want the store's version kept", got)
	}
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "edited differently") }) {
		t.Errorf("conflict not reported: %q", rep.Notes)
	}
}

func TestTwoWayStoreEditBeatsCLIEdit(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(setArgs("x", "claude"))
	defs, _ := w.l.LoadMCPDefs()
	defs.Servers["x"] = MCPDef{Command: "run", Args: []string{"store"}}
	_ = defs.Save(w.l)

	w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"store"}) {
		t.Fatalf("store args = %q", got)
	}
	if data, _ := os.ReadFile(w.claude); !strings.Contains(string(data), `"store"`) {
		t.Fatalf("claude was not brought back to the store's version:\n%s", data)
	}
}

func TestTwoWayEditBeatsDelete(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "y"}})
	w.editClaude(setArgs("x", "2"))
	data := w.codexText()
	_ = os.WriteFile(w.codex, []byte(removeTOMLTable(data, "mcp_servers", "x")), 0o644)

	rep := w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"2"}) {
		t.Fatalf("store = %q, want the edit kept", got)
	}
	if !strings.Contains(w.codexText(), `args = ["2"]`) {
		t.Fatalf("codex not restored with the edit:\n%s", w.codexText())
	}
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "kept the edit") }) {
		t.Errorf("edit/delete conflict not reported: %q", rep.Notes)
	}
}

func TestTwoWayResetIsNotADeletion(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}, "y": {Command: "y"}}, "foo", "bar")

	// A missing file is unknown, not empty.
	_ = os.Remove(w.claude)
	_ = os.RemoveAll(w.skillA)
	w.sync(SyncOptions{})
	if len(w.store()) != 2 {
		t.Fatalf("store lost servers after a missing file: %v", w.store())
	}

	// Every item gone at once looks like a reinstall.
	w.editClaude(func(s map[string]any) { delete(s, "x"); delete(s, "y") })
	for _, s := range []string{"foo", "bar"} {
		_ = os.Remove(filepath.Join(w.skillA, s))
	}
	rep := w.sync(SyncOptions{})
	if len(w.store()) != 2 {
		t.Fatalf("store lost servers in a reset: %v", w.store())
	}
	if skills, _ := w.l.Skills(); len(skills) != 2 {
		t.Fatalf("store lost skills in a reset: %v", skills)
	}
	if len(rep.Notes) == 0 {
		t.Error("reset not reported")
	}
	if data, _ := os.ReadFile(w.claude); !strings.Contains(string(data), `"x"`) {
		t.Fatalf("claude not restored:\n%s", data)
	}
}

func TestTwoWayWithoutBaselineDetectsNothing(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	lock, _ := LoadLock(w.l.LockPath())
	for i := range lock.Entries {
		lock.Entries[i].Items = nil
	}
	_ = lock.Save(w.l.LockPath())
	w.editClaude(setArgs("x", "2"))

	w.sync(SyncOptions{})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"1"}) {
		t.Fatalf("an older lock pulled an edit: %q", got)
	}
	if lock, _ := LoadLock(w.l.LockPath()); len(lock.Baseline("claude", "mcp", w.claude)) == 0 {
		t.Error("baseline not recorded")
	}
}

func TestTwoWayLiteralValueChangeIsNotAnEdit(t *testing.T) {
	t.Setenv("TW_KEY", "one")
	l := testLayout(t)
	cursor := filepath.Join(t.TempDir(), "mcp.json")
	_ = (&MCPDefs{Servers: map[string]MCPDef{
		"x": {Command: "run", Env: []string{"TW_KEY"}},
		"r": {URL: "https://example.test/mcp", Env: []string{"TW_KEY"}},
	}}).Save(l)
	reg := syncRegistry(t, syncStub{id: "cursor", t: adapter.ConfigTargets{
		MCP: adapter.MCPConfigSpec{Path: cursor, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"},
	}})
	run := func() {
		if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	data, _ := os.ReadFile(cursor)
	_ = os.WriteFile(cursor, []byte(strings.ReplaceAll(string(data), "one", "two")), 0o600)
	t.Setenv("TW_KEY", "")

	run()
	defs, _ := l.LoadMCPDefs()
	if got := defs.Servers["x"].Env; !slices.Equal(got, []string{"TW_KEY"}) {
		t.Fatalf("x env = %q", got)
	}
	if got := defs.Servers["r"].Env; !slices.Equal(got, []string{"TW_KEY"}) {
		t.Fatalf("r env = %q", got)
	}
}

func TestTwoWayDryRunWritesNothing(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}, "y": {Command: "y"}}, "foo", "bar")
	w.editClaude(setArgs("x", "2"))
	_ = os.Remove(filepath.Join(w.skillA, "foo"))
	before := snapshot(t, filepath.Dir(w.l.Root), filepath.Dir(w.claude))

	rep := w.sync(SyncOptions{DryRun: true})
	if after := snapshot(t, filepath.Dir(w.l.Root), filepath.Dir(w.claude)); !maps.Equal(before, after) {
		t.Fatal("dry run changed files")
	}
	joined := strings.Join(rep.Lines, "\n")
	for _, want := range []string{"would be edited ← claude", "would be removed ← deleted in claude", "codex        mcp"} {
		if !strings.Contains(joined, want) {
			t.Errorf("dry run lines lack %q:\n%s", want, joined)
		}
	}
	if !slices.ContainsFunc(rep.Diffs, func(d SyncDiff) bool { return d.CLI == "store" && d.Kind == "mcp" }) {
		t.Error("no store diff for the pulled edit")
	}

	real := w.sync(SyncOptions{})
	if strings.ReplaceAll(joined, "would be ", "") != stripBackups(real.Lines) {
		t.Errorf("dry run and real run disagree:\ndry:  %s\nreal: %s", joined, stripBackups(real.Lines))
	}
}

func TestTwoWayAdoptsNewServerByDefault(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}})
	w.editClaude(func(s map[string]any) { s["mine"] = map[string]any{"command": "mine", "args": []any{"a"}} })

	w.sync(SyncOptions{})
	if _, ok := w.store()["mine"]; !ok {
		t.Fatal("new server not adopted")
	}
	if !strings.Contains(w.codexText(), `"mine"`) {
		t.Fatalf("codex did not get the new server:\n%s", w.codexText())
	}
}

func TestOneWayOverwritesCLIEdits(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run", Args: []string{"1"}}})
	w.editClaude(setArgs("x", "2"))
	w.editClaude(func(s map[string]any) { s["mine"] = map[string]any{"command": "mine"} })

	rep := w.sync(SyncOptions{OneWay: true})
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"1"}) {
		t.Fatalf("one-way pulled an edit: %q", got)
	}
	if _, ok := w.store()["mine"]; ok {
		t.Fatal("one-way adopted without Adopt")
	}
	if len(rep.Pending) != 1 {
		t.Errorf("pending = %v, want the new server", rep.Pending)
	}
}

func backedUp(t *testing.T, l Layout, base string) bool {
	t.Helper()
	found := false
	_ = filepath.WalkDir(l.BackupsDir(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == base {
			found = true
		}
		return nil
	})
	return found
}

func snapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				target, _ := os.Readlink(path)
				out[path] = "-> " + target
				return nil
			}
			if !d.IsDir() {
				data, _ := os.ReadFile(path)
				out[path] = string(data)
			}
			return nil
		})
	}
	return out
}

func stripBackups(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		if j := strings.Index(l, " (backup "); j >= 0 {
			l = l[:j]
		}
		out[i] = l
	}
	return strings.Join(out, "\n")
}

func TestTwoWayUnremovableSkillDeletionIsANoteNotAnAbort(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "run"}}, "Odd_Name", "keeper")
	if _, err := os.Lstat(filepath.Join(w.skillA, "Odd_Name")); err != nil {
		t.Fatalf("oddly named skill was not linked: %v", err)
	}
	_ = os.Remove(filepath.Join(w.skillA, "Odd_Name"))
	w.editClaude(setArgs("x", "2"))

	rep := w.sync(SyncOptions{})
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "Odd_Name") }) {
		t.Errorf("failed removal not reported: %q", rep.Notes)
	}
	if got := w.store()["x"].Args; !slices.Equal(got, []string{"2"}) {
		t.Errorf("the MCP pull was skipped: args = %q", got)
	}
}

func TestSyncDoesNotAdoptSkillsWithInvalidNames(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{})
	writeSkillDir(t, w.skillA, "My_Skill", "# odd\n")

	rep := w.sync(SyncOptions{})
	if _, err := os.Stat(w.l.SkillDir("My_Skill")); err == nil {
		t.Fatal("invalid-named skill was adopted")
	}
	if len(rep.Adopted) != 0 {
		t.Errorf("adopted %v", names(rep.Adopted))
	}
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "My_Skill") }) {
		t.Errorf("skipped skill not reported: %q", rep.Notes)
	}
}

func editStoreSkill(t *testing.T, l Layout, name, body string) {
	t.Helper()
	if err := os.WriteFile(l.SkillPath(name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTwoWayEditedSkillBeatsDeletion(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{}, "foo", "bar")
	editStoreSkill(t, w.l, "foo", "---\nname: foo\n---\nedited in the store")
	_ = os.Remove(filepath.Join(w.skillA, "foo"))

	rep := w.sync(SyncOptions{})
	if _, err := os.Stat(w.l.SkillDir("foo")); err != nil {
		t.Fatal("edited skill was removed from the store")
	}
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "foo") && strings.Contains(s, "kept the edit") }) {
		t.Errorf("no note: %q", rep.Notes)
	}
	if _, err := os.Lstat(filepath.Join(w.skillA, "foo")); err != nil {
		t.Error("skill was not relinked in the CLI that deleted it")
	}
	if again := w.sync(SyncOptions{}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

func TestTwoWaySkillBaselineWithoutFingerprintStillDeletes(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{}, "foo", "bar")
	lock, err := LoadLock(w.l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	for i := range lock.Entries {
		for name, it := range lock.Entries[i].Items {
			it.Fingerprint = ""
			lock.Entries[i].Items[name] = it
		}
	}
	if err := lock.Save(w.l.LockPath()); err != nil {
		t.Fatal(err)
	}
	editStoreSkill(t, w.l, "foo", "---\nname: foo\n---\nedited")
	_ = os.Remove(filepath.Join(w.skillA, "foo"))

	w.sync(SyncOptions{})
	if _, err := os.Stat(w.l.SkillDir("foo")); !os.IsNotExist(err) {
		t.Fatal("foo still in the store")
	}
}

func TestSyncReportsLocalSkillEditAsNotShared(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{}, "foo", "bar")
	link := filepath.Join(w.skillA, "foo")
	_ = os.Remove(link)
	writeSkillDir(t, w.skillA, "foo", "---\nname: foo\n---\nlocal edit")

	rep := w.sync(SyncOptions{})
	if !slices.ContainsFunc(rep.Notes, func(s string) bool { return strings.Contains(s, "foo") && strings.Contains(s, "local edit") }) {
		t.Errorf("local edit not reported: %q", rep.Notes)
	}
	if data, _ := os.ReadFile(filepath.Join(link, "SKILL.md")); !strings.Contains(string(data), "local edit") {
		t.Error("the local directory was overwritten")
	}
	if data, _ := os.ReadFile(w.l.SkillPath("foo")); strings.Contains(string(data), "local edit") {
		t.Error("the local edit was adopted into the store")
	}
	if again := w.sync(SyncOptions{}); again.Changed() {
		t.Fatalf("second sync changed: %q", again.Lines)
	}
}

// one_way with adopt still adopts on a real run, so its dry run must show
// the adopted server reaching the other CLIs too.
func TestOneWayAdoptDryRunMatchesRealRun(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{"x": {Command: "x"}})
	w.editClaude(func(s map[string]any) { s["mine"] = map[string]any{"command": "mine", "args": []any{"a"}} })

	dry := w.sync(SyncOptions{DryRun: true, OneWay: true, Adopt: true})
	if len(dry.Pending) != 0 {
		t.Errorf("pending = %v; adopt takes them all", dry.Pending)
	}
	if !slices.ContainsFunc(dry.Diffs, func(d SyncDiff) bool { return d.CLI == "codex" && strings.Contains(d.Text, "mine") }) {
		t.Fatalf("dry run does not show the adopted server reaching codex: %+v", dry.Diffs)
	}
	w.sync(SyncOptions{OneWay: true, Adopt: true})
	if !strings.Contains(w.codexText(), `"mine"`) {
		t.Fatal("real run did not push the adopted server")
	}
}

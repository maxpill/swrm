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

func hasLine(lines []string, parts ...string) bool {
	return slices.ContainsFunc(lines, func(l string) bool {
		for _, p := range parts {
			if !strings.Contains(l, p) {
				return false
			}
		}
		return true
	})
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func syncWith(t *testing.T, l Layout, reg adapter.Registry, opts SyncOptions) SyncReport {
	t.Helper()
	opts.Registry = reg
	rep, err := l.Sync(context.Background(), opts)
	if err != nil || len(rep.Errs) > 0 {
		t.Fatalf("sync: %v %v", err, rep.Errs)
	}
	return rep
}

func TestSyncLeavesACLISkillsDirThatIsTheStoresAlone(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		syncEnv(t)
		l := testLayout(t)
		cli := filepath.Join(t.TempDir(), "claude", "skills")
		if reverse {
			// store/skills -> the CLI's dir
			if err := os.MkdirAll(cli, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(l.SkillsDir()); err != nil {
				t.Fatal(err)
			}
			symlink(t, cli, l.SkillsDir())
		} else {
			symlink(t, l.SkillsDir(), cli)
		}
		addSkill(t, l, "alpha")
		reg := syncRegistry(t, syncStub{id: "claude", t: adapter.ConfigTargets{SkillsDir: cli}})
		for range 2 {
			rep := syncWith(t, l, reg, SyncOptions{})
			if !hasLine(rep.Notes, "claude", "skills", "store") {
				t.Errorf("reverse=%v: no note about the shared dir:\n%s", reverse, strings.Join(rep.Notes, "\n"))
			}
		}
		if _, err := os.Stat(filepath.Join(l.SkillDir("alpha"), "SKILL.md")); err != nil {
			t.Fatalf("reverse=%v: store skill lost: %v", reverse, err)
		}
	}
}

func TestSyncSkillsSharedKeepsAnEntryThatIsTheSourceItself(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "alpha")
	acts, err := l.syncSkillsShared("claude", l.SkillsDir(), map[string]string{"alpha": l.SkillDir("alpha")}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 || acts[0].Action != "kept" {
		t.Errorf("actions = %+v", acts)
	}
	if _, err := os.Stat(filepath.Join(l.SkillDir("alpha"), "SKILL.md")); err != nil {
		t.Fatalf("skill lost: %v", err)
	}
}

func TestSyncLeavesACLICommandsDirThatIsTheStoresAlone(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	cli := filepath.Join(t.TempDir(), "claude", "commands")
	symlink(t, l.CommandsDir(), cli)
	writeFile(t, l.CommandPath("hello"), "Say hello\n")
	reg := syncRegistry(t, syncStub{id: "claude", t: adapter.ConfigTargets{
		Commands: adapter.CommandsSpec{Dir: cli, Format: adapter.CommandsClaudeMD},
	}})
	for range 2 {
		syncWith(t, l, reg, SyncOptions{})
	}
	if got := read(t, l.CommandPath("hello")); got != "Say hello\n" {
		t.Errorf("store command rewritten:\n%s", got)
	}
}

// twoCommands is the items fixture after a sync with two store commands, so
// losing one is not a reset.
func twoCommands(t *testing.T) *itemsFixture {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	writeFile(t, f.l.CommandPath("other"), "Other\n")
	f.sync(SyncOptions{})
	return f
}

func TestSyncAdoptsACopiedManagedCommand(t *testing.T) {
	f := twoCommands(t)
	mine := filepath.Join(f.oc, "commands", "mine.md")
	writeFile(t, filepath.Join(f.oc, "commands", "mine-v2.md"), read(t, mine)+"my tweak\n")
	rep := f.dryThenReal()
	if hasLine(rep.Lines, "removed") || !exists(mine) {
		t.Errorf("a copy removed the original:\n%s", strings.Join(rep.Lines, "\n"))
	}
	for _, p := range []string{f.l.CommandPath("mine-v2"), filepath.Join(f.claude, "commands", "mine-v2.md"), filepath.Join(f.oc, "commands", "mine-v2.md")} {
		if got := read(t, p); !strings.Contains(got, "Do mine\nmy tweak\n") {
			t.Errorf("%s = %q", p, got)
		}
	}
}

func TestCodexReconcileBacksUpEvenWithAManagedBlock(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := (&MCPDefs{Servers: map[string]MCPDef{"fs": {Command: "npx"}}}).Save(l); err != nil {
		t.Fatal(err)
	}
	if _, err := codexSync(t, l, cfg); err != nil {
		t.Fatal(err)
	}
	data := read(t, cfg)
	writeFile(t, cfg, "[mcp_servers.fs]\ncommand = \"mine\"\nargs = [\"--x\"]\n\n"+data)
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}}
	if _, changed, _, err := l.SyncMCP("codex", targets, &Manifest{}, false, true); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !backedUp(t, l, "config.toml") {
		t.Error("the user's table was replaced without a backup")
	}
}

func disablePlugin(t *testing.T, l Layout, entry string) {
	t.Helper()
	m, err := LoadManifest(l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	m.Plugins.Disabled = append(m.Plugins.Disabled, entry)
	if err := m.Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileKeepsStoreSkillShadowingADisabledPlugin(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	addSkill(t, f.l, "pskill")
	disablePlugin(t, f.l, "kit")
	rep := f.sync(SyncOptions{Reconcile: true})
	if _, err := os.Stat(f.l.SkillDir("pskill")); err != nil {
		t.Fatal("--reconcile removed a store skill for a disabled plugin")
	}
	if hasLine(rep.Notes, "shadows plugin") {
		t.Errorf("shadow note for a disabled plugin:\n%s", strings.Join(rep.Notes, "\n"))
	}
	m, _ := LoadManifest(f.l.ManifestPath())
	all := f.reg.All()
	if got := f.l.ShadowedPluginSkills(f.l.Plugins(all), m, all); len(got) != 0 {
		t.Errorf("ShadowedPluginSkills = %v", got)
	}
}

func TestCommandNamedLikeADisabledPluginSkillIsRenderedAsASkill(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.CommandPath("pskill"), "Run it\n")
	disablePlugin(t, f.l, "kit")
	f.sync(SyncOptions{})
	owned, target := f.l.ownsLink(filepath.Join(f.agentsHome, "pskill"))
	if !owned || !strings.HasPrefix(target, f.l.RenderDir()) {
		t.Errorf("codex pskill = %v %q, want the command's render", owned, target)
	}
}

func setDisabled(t *testing.T, l Layout, fn func(m *Manifest)) {
	t.Helper()
	m, err := LoadManifest(l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	fn(m)
	if err := m.Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
}

// A toggle whose forward pass failed part way leaves the old baseline; the
// link swrm removed is not the user deleting the skill.
func TestPullBackIgnoresSkillDisabledForThatCLI(t *testing.T) {
	w := newTwoWay(t, map[string]MCPDef{}, "alpha", "beta")
	setDisabled(t, w.l, func(m *Manifest) { m.Skills.Disabled = []string{"codex:alpha"} })
	if err := os.Remove(filepath.Join(w.skillB, "alpha")); err != nil {
		t.Fatal(err)
	}
	rep := w.sync(SyncOptions{})
	if _, err := os.Stat(w.l.SkillDir("alpha")); err != nil {
		t.Fatalf("disabled skill removed from the store:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestPullBackIgnoresCommandDisabledForThatCLI(t *testing.T) {
	f := twoCommands(t)
	setDisabled(t, f.l, func(m *Manifest) { m.Commands.Disabled = []string{"opencode:mine"} })
	if err := os.Remove(filepath.Join(f.oc, "commands", "mine.md")); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	if _, err := os.Stat(f.l.CommandPath("mine")); err != nil {
		t.Fatal("disabled command removed from the store")
	}
}

func TestFailedCommandWriteStillReportsWhatItDid(t *testing.T) {
	f := twoCommands(t)
	writeFile(t, f.l.CommandPath("mine"), "---\ndescription: my command\n---\nDo mine, v2\n")
	writeFile(t, f.l.CommandPath("zz"), "Zz\n")
	if err := os.MkdirAll(filepath.Join(f.oc, "commands", "zz.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) == 0 {
		t.Fatal("expected the blocked write to fail")
	}
	if !hasLine(rep.Lines, "opencode", "mine", "updated") {
		t.Errorf("partial write not reported:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestFailedPluginLinkStillReportsWhatItChanged(t *testing.T) {
	f := newItemsFixture(t)
	symlink(t, filepath.Join(f.root, "gone"), f.l.PluginLink("old"))
	writeFile(t, f.l.PluginLink("kit"), "not a link\n")
	rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) == 0 {
		t.Fatal("expected the plugin link to fail")
	}
	if !hasLine(rep.Lines, "plugin", "old", "unlinked") {
		t.Errorf("unlink not reported:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestUnreadableStoreCommandIsANote(t *testing.T) {
	f := newItemsFixture(t)
	symlink(t, filepath.Join(f.root, "missing.md"), f.l.CommandPath("bad"))
	rep := f.sync(SyncOptions{})
	if !hasLine(rep.Notes, "bad") {
		t.Errorf("no note for the unreadable command:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

func TestSharedCommandsDirDoesNotChurn(t *testing.T) {
	f := newItemsFixture(t)
	symlink(t, filepath.Join(f.claude, "commands"), filepath.Join(f.oc, "commands"))
	f.sync(SyncOptions{})
	f.sync(SyncOptions{})
	if rep := f.sync(SyncOptions{}); len(rep.Lines) != 0 {
		t.Errorf("shared dir churns:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestReorderedPluginHooksAreLeftInPlace(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	path := filepath.Join(f.codex, "hooks.json")
	doc := map[string]any{}
	if err := decodeJSON([]byte(read(t, path)), &doc); err != nil {
		t.Fatal(err)
	}
	hooks := doc["hooks"].(map[string]any)
	list := hooks["SessionStart"].([]any)
	hooks["SessionStart"] = append(list, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "echo mine"}}})
	data, err := encodeJSON(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
	if rep := f.sync(SyncOptions{DryRun: true}); hasLine(rep.Lines, "plugin hooks") {
		t.Errorf("dry run rewrites unchanged plugin hooks:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if rep := f.sync(SyncOptions{}); hasLine(rep.Lines, "plugin hooks") {
		t.Errorf("unchanged plugin hooks rewritten:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if read(t, path) != string(data) {
		t.Error("hook file changed")
	}
}

func TestDeletedCommandSkillLinkIsANote(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	link := filepath.Join(f.agentsHome, "mine")
	if owned, _ := f.l.ownsLink(link); !owned {
		t.Fatal("fixture: no command-as-skill link in codex")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	rep := f.sync(SyncOptions{})
	if !hasLine(rep.Notes, "mine", "codex") {
		t.Errorf("no note for the deleted command link:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

func TestUnreadableStoreCommandLeavesCLICopiesAlone(t *testing.T) {
	f := twoCommands(t)
	oc := filepath.Join(f.oc, "commands", "mine.md")
	before := read(t, oc)
	store := read(t, f.l.CommandPath("mine"))
	if err := os.Remove(f.l.CommandPath("mine")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(f.root, "missing.md"), f.l.CommandPath("mine"))
	for range 2 {
		f.sync(SyncOptions{})
		if _, err := os.Stat(oc); err != nil || read(t, oc) != before {
			t.Fatalf("CLI copy of an unreadable store command touched: %v", err)
		}
	}
	if err := os.Remove(f.l.CommandPath("mine")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.l.CommandPath("mine"), store)
	if err := os.Remove(oc); err != nil {
		t.Fatal(err)
	}
	rep := f.sync(SyncOptions{})
	if !hasLine(rep.Lines, "mine", "removed ← deleted in opencode") {
		t.Errorf("baseline lost while unreadable; deletion not seen:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestOneBlockedPluginLinkDoesNotStopTheRest(t *testing.T) {
	f := newItemsFixture(t)
	other := filepath.Join(f.root, "plugins", "zed", "1.0.0")
	writeFile(t, filepath.Join(other, "skills", "zskill", "SKILL.md"), "---\nname: zskill\ndescription: z\n---\nz\n")
	f.reg = adapter.MustNewRegistry(pluginSyncAdapter{
		fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{SkillsDir: filepath.Join(f.claude, "skills")}},
		plugins:         []adapter.Plugin{{Name: "kit", Root: f.plugin}, {Name: "zed", Root: other}},
	})
	writeFile(t, f.l.PluginLink("kit"), "not a link\n")
	rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errs) == 0 {
		t.Fatal("expected kit's link to fail")
	}
	if target, err := os.Readlink(f.l.PluginLink("zed")); err != nil || target != other {
		t.Fatalf("zed not linked after kit failed: %q %v", target, err)
	}
}

func TestPluginEnabledFromTwoMarketplacesIsANote(t *testing.T) {
	f := newItemsFixture(t)
	f.reg = adapter.MustNewRegistry(pluginSyncAdapter{
		fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{SkillsDir: filepath.Join(f.claude, "skills")}},
		plugins:         []adapter.Plugin{{Name: "kit", Root: f.plugin}, {Name: "kit", Root: filepath.Join(f.root, "other")}},
	})
	rep := f.sync(SyncOptions{})
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, `"kit" is enabled twice`) }) {
		t.Errorf("no duplicate note:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

func TestPluginManifestPathsStayInsideThePlugin(t *testing.T) {
	for rel, ok := range map[string]bool{"x/.mcp.json": true, "..foo/a": true, "../../.claude.json": false, "/etc/x": false, "a/../../b": false} {
		if _, got := pluginRel(rel); got != ok {
			t.Errorf("pluginRel(%q) = %v, want %v", rel, got, ok)
		}
	}
}

func TestPluginCollisionsAreNotes(t *testing.T) {
	f := newItemsFixture(t)
	second := filepath.Join(f.root, "plugins", "kit2", "1.0.0")
	writeFile(t, filepath.Join(second, "commands", "pcmd.md"), "---\ndescription: other\n---\nOther\n")
	writeFile(t, filepath.Join(second, "skills", "pskill", "SKILL.md"), "---\nname: pskill\ndescription: o\n---\no\n")
	f.reg = adapter.MustNewRegistry(pluginSyncAdapter{
		fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{SkillsDir: filepath.Join(f.claude, "skills")}},
		plugins:         []adapter.Plugin{{Name: "kit", Root: f.plugin}, {Name: "kit2", Root: second}},
	})
	defs := &MCPDefs{Servers: map[string]MCPDef{"pmcp": {Command: "mine"}}}
	if err := defs.Save(f.l); err != nil {
		t.Fatal(err)
	}
	rep := f.sync(SyncOptions{})
	for _, want := range []string{"pcmd", "plugin kit's shadows plugin kit2's", "pskill", "plugin kit2's is shadowed by plugin kit's", "pmcp", "the store's shadows plugin kit's"} {
		if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, want) }) {
			t.Errorf("no note with %q:\n%s", want, strings.Join(rep.Notes, "\n"))
		}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

type pluginSyncAdapter struct {
	fakeSyncAdapter
	plugins []adapter.Plugin
}

func (p pluginSyncAdapter) Plugins() ([]adapter.Plugin, error) { return p.plugins, nil }

// itemsFixture is four CLIs the way the real ones lay out commands and
// agents, with the first a plugin source shipping one plugin.
type itemsFixture struct {
	t                           *testing.T
	l                           Layout
	root, claude, codex, oc, ag string
	agentsHome                  string
	plugin                      string
	reserved                    []string // opencode's built-in agent names
	reg                         adapter.Registry
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newItemsFixture(t *testing.T) *itemsFixture {
	t.Helper()
	syncEnv(t)
	root := t.TempDir()
	f := &itemsFixture{t: t, l: testLayout(t), root: root,
		claude: filepath.Join(root, "claude"), codex: filepath.Join(root, "codex"),
		oc: filepath.Join(root, "opencode"), ag: filepath.Join(root, "agy"),
		agentsHome: filepath.Join(root, "agents-skills")}

	f.plugin = filepath.Join(root, "plugins", "kit", "1.0.0")
	writeFile(t, filepath.Join(f.plugin, "skills", "pskill", "SKILL.md"), "---\nname: pskill\ndescription: p\n---\nv1\n")
	writeFile(t, filepath.Join(f.plugin, "commands", "pcmd.md"), "---\ndescription: plugin cmd\n---\nRun ${CLAUDE_PLUGIN_ROOT}/x.sh\n")
	writeFile(t, filepath.Join(f.plugin, "agents", "pagent.md"), "---\nname: pagent\ndescription: plugin agent\ntools: Read\n---\nAgent body\n")
	writeFile(t, filepath.Join(f.plugin, "hooks", "hooks.json"),
		`{"hooks":{"SessionStart":[{"matcher":"startup","hooks":[{"type":"command","command":"\"${CLAUDE_PLUGIN_ROOT}/hooks/start\" go"}]}]}}`)
	writeFile(t, filepath.Join(f.plugin, ".mcp.json"), `{"mcpServers":{"pmcp":{"command":"${CLAUDE_PLUGIN_ROOT}/bin/srv","args":["--x"]}}}`)

	writeFile(t, filepath.Join(f.claude, "commands", "mine.md"), "---\ndescription: my command\nallowed-tools: Bash\n---\nDo mine\n")
	writeFile(t, filepath.Join(f.ag, "agents", "plan", "agent.md"), "---\nname: plan\ndescription: Plans\ntools:\n  - view_file\n---\nPlan it.\n")
	f.reg = f.registry(f.plugin)
	return f
}

func (f *itemsFixture) registry(pluginRoot string) adapter.Registry {
	return adapter.MustNewRegistry(
		pluginSyncAdapter{
			fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{
				SkillsDir: filepath.Join(f.claude, "skills"),
				Commands:  adapter.CommandsSpec{Dir: filepath.Join(f.claude, "commands"), Format: adapter.CommandsClaudeMD},
				Agents:    adapter.AgentsSpec{Dir: filepath.Join(f.claude, "agents"), Format: adapter.AgentsClaudeMD},
			}},
			plugins: []adapter.Plugin{{Name: "kit", Root: pluginRoot}},
		},
		fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: f.agentsHome,
			Hooks: adapter.HooksSpec{
				ConfigPath: filepath.Join(f.codex, "hooks.json"), Contract: adapter.HooksExitCode,
				Binding:      adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse"},
				PluginEvents: []string{"SessionStart", "PreToolUse"},
			},
			Commands: adapter.CommandsSpec{Format: adapter.CommandsAsSkills},
			Agents:   adapter.AgentsSpec{Dir: filepath.Join(f.codex, "agents"), Format: adapter.AgentsCodexTOML},
		}},
		fakeSyncAdapter{id: "opencode", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: filepath.Join(f.oc, "skills"),
			MCP:       adapter.MCPConfigSpec{Path: filepath.Join(f.oc, "opencode.json"), Format: adapter.MCPOpenCodeJSON, ServersKey: "mcp"},
			Commands:  adapter.CommandsSpec{Dir: filepath.Join(f.oc, "commands"), Format: adapter.CommandsOpenCodeMD},
			Agents:    adapter.AgentsSpec{Dir: filepath.Join(f.oc, "agents"), Format: adapter.AgentsOpenCodeMD, Reserved: f.reserved},
		}},
		fakeSyncAdapter{id: "antigravity", installed: true, targets: adapter.ConfigTargets{
			SkillsDir: filepath.Join(f.ag, "skills"),
			Commands:  adapter.CommandsSpec{Format: adapter.CommandsAsSkills},
			Agents:    adapter.AgentsSpec{Dir: filepath.Join(f.ag, "agents"), Format: adapter.AgentsAgyDir},
		}},
	)
}

func (f *itemsFixture) sync(opts SyncOptions) SyncReport {
	f.t.Helper()
	opts.Registry = f.reg
	rep, err := f.l.Sync(context.Background(), opts)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(rep.Errs) > 0 {
		f.t.Fatalf("errs: %v", rep.Errs)
	}
	return rep
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSyncCarriesCommandsAgentsAndPlugins(t *testing.T) {
	f := newItemsFixture(t)
	dry := f.sync(SyncOptions{DryRun: true})
	rep := f.sync(SyncOptions{})

	norm := func(lines []string) []string {
		var out []string
		for _, l := range lines {
			out = append(out, strings.Replace(l, "would adopt from", "adopted from", 1))
		}
		slices.Sort(out)
		return out
	}
	if got, want := norm(dry.Lines), norm(rep.Lines); !slices.Equal(got, want) {
		t.Errorf("dry run reported\n%s\nreal run did\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Kind and name each start in one column, whatever the kind.
	const name = 25
	for _, l := range rep.Lines {
		if len(l) <= name || l[name-1] != ' ' || l[name] == ' ' {
			t.Errorf("name does not start at column %d: %q", name, l)
		}
	}

	// The Claude command is adopted and its original becomes swrm's file.
	if got := read(t, f.l.CommandPath("mine")); got != "---\ndescription: my command\nallowed-tools: Bash\n---\nDo mine\n" {
		t.Errorf("store command = %q", got)
	}
	if got := read(t, filepath.Join(f.claude, "commands", "mine.md")); !isManaged(got) || stripMarker(got) != read(t, f.l.CommandPath("mine")) {
		t.Errorf("claude's command was not replaced by the managed copy:\n%s", got)
	}
	if got := read(t, filepath.Join(f.oc, "commands", "mine.md")); !strings.HasPrefix(got, "---\ndescription: my command\n---\n\nDo mine\n") || !isManaged(got) {
		t.Errorf("opencode command = %q", got)
	}
	// Codex has no command files: the command is a user-invoked skill.
	skill := read(t, filepath.Join(f.agentsHome, "mine", "SKILL.md"))
	if !strings.Contains(skill, "name: mine\n") || !strings.Contains(skill, "disable-model-invocation: true") {
		t.Errorf("codex command skill = %q", skill)
	}

	// The plugin reaches every CLI but the one that loads it natively.
	if _, err := os.Lstat(filepath.Join(f.claude, "skills", "pskill")); err == nil {
		t.Error("plugin skill linked into its own source CLI")
	}
	if _, err := os.Lstat(filepath.Join(f.claude, "agents", "pagent.md")); err == nil {
		t.Error("plugin agent written into its own source CLI")
	}
	if got := read(t, filepath.Join(f.agentsHome, "pskill", "SKILL.md")); !strings.Contains(got, "v1") {
		t.Errorf("plugin skill in codex = %q", got)
	}
	target, _ := os.Readlink(filepath.Join(f.agentsHome, "pskill"))
	if !strings.HasPrefix(target, f.l.PluginLink("kit")+"/") {
		t.Errorf("plugin skill links to %s, not through the stable plugin link", target)
	}
	if got := read(t, filepath.Join(f.oc, "commands", "pcmd.md")); !strings.Contains(got, "Run "+f.l.PluginLink("kit")+"/x.sh") {
		t.Errorf("plugin command root not resolved: %q", got)
	}
	codexAgent := read(t, filepath.Join(f.codex, "agents", "pagent.toml"))
	if !strings.HasPrefix(codexAgent, tomlMarker) || !strings.Contains(codexAgent, `developer_instructions = "Agent body\n"`) || strings.Contains(codexAgent, "Read") {
		t.Errorf("codex agent = %q", codexAgent)
	}
	hooks := read(t, filepath.Join(f.codex, "hooks.json"))
	if !strings.Contains(hooks, `"command": "CLAUDE_PLUGIN_ROOT=`+f.l.PluginLink("kit")+` \"`+f.l.PluginLink("kit")+`/hooks/start\" go"`) {
		t.Errorf("codex hooks = %s", hooks)
	}
	var oc struct {
		MCP map[string]struct{ Command []string } `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(f.oc, "opencode.json"))), &oc); err != nil {
		t.Fatal(err)
	}
	if got := oc.MCP["pmcp"].Command; !slices.Equal(got, []string{f.l.PluginLink("kit") + "/bin/srv", "--x"}) {
		t.Errorf("plugin MCP server in opencode = %v", got)
	}
	if data, _ := os.ReadFile(f.l.MCPFile()); strings.Contains(string(data), "pmcp") {
		t.Error("a plugin's MCP server was put in the store")
	}

	// A lossy agent reaches the others but stays as it was in its own CLI.
	if got := read(t, filepath.Join(f.ag, "agents", "plan", "agent.md")); got != "---\nname: plan\ndescription: Plans\ntools:\n  - view_file\n---\nPlan it.\n" {
		t.Errorf("agy's own agent was touched:\n%s", got)
	}
	if got := read(t, filepath.Join(f.claude, "agents", "plan.md")); !strings.HasPrefix(got, "---\nname: plan\ndescription: Plans\n---\n\nPlan it.\n") {
		t.Errorf("claude agent from agy = %q", got)
	}

	if again := f.sync(SyncOptions{}); len(again.Lines) != 0 {
		t.Errorf("second sync was not a no-op:\n%s", strings.Join(again.Lines, "\n"))
	}
}

func TestSyncPullsBackCommandDeletionAndKeepsHandEdits(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})

	// Two store items, so deleting one is not a reset.
	writeFile(t, f.l.CommandPath("other"), "Other\n")
	f.sync(SyncOptions{})

	if err := os.Remove(filepath.Join(f.oc, "commands", "mine.md")); err != nil {
		t.Fatal(err)
	}
	rep := f.sync(SyncOptions{})
	if !slices.ContainsFunc(rep.Lines, func(l string) bool {
		return strings.Contains(l, "mine") && strings.Contains(l, "removed ← deleted in opencode")
	}) {
		t.Errorf("deletion not pulled back:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if _, err := os.Stat(f.l.CommandPath("mine")); err == nil {
		t.Error("store command survived its deletion")
	}
	if _, err := os.Stat(filepath.Join(f.claude, "commands", "mine.md")); err == nil {
		t.Error("deleted command still in claude")
	}

	agent := filepath.Join(f.codex, "agents", "pagent.toml")
	edited := read(t, agent) + "model = \"gpt-x\"\n"
	writeFile(t, agent, edited)
	for range 2 {
		rep = f.sync(SyncOptions{})
		if read(t, agent) != edited {
			t.Fatal("a hand-edited managed agent was overwritten")
		}
		if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, "pagent") && strings.Contains(n, "edited by hand") }) {
			t.Errorf("no hand-edit note:\n%s", strings.Join(rep.Notes, "\n"))
		}
	}
	f.sync(SyncOptions{Reconcile: true})
	if read(t, agent) == edited {
		t.Error("--reconcile did not restore the managed agent")
	}
	backups, _ := filepath.Glob(filepath.Join(f.l.BackupsDir(), "*", "pagent.toml"))
	if !slices.ContainsFunc(backups, func(p string) bool { return read(t, p) == edited }) {
		t.Errorf("the hand edit --reconcile overwrote was not backed up: %v", backups)
	}
}

func TestSyncFollowsPluginUpdateAndHandsShadowedSkillBack(t *testing.T) {
	f := newItemsFixture(t)
	addSkill(t, f.l, "pskill") // a frozen copy of the plugin's skill
	rep := f.sync(SyncOptions{})
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, "shadows plugin kit") }) {
		t.Errorf("no shadow note:\n%s", strings.Join(rep.Notes, "\n"))
	}
	f.sync(SyncOptions{Reconcile: true})
	if _, err := os.Stat(f.l.SkillDir("pskill")); err == nil {
		t.Fatal("--reconcile kept the store copy")
	}
	if got := read(t, filepath.Join(f.agentsHome, "pskill", "SKILL.md")); !strings.Contains(got, "v1") {
		t.Fatalf("codex skill = %q", got)
	}

	next := filepath.Join(f.root, "plugins", "kit", "2.0.0")
	if err := copyDir(f.plugin, next); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(next, "skills", "pskill", "SKILL.md"), "---\nname: pskill\ndescription: p\n---\nv2\n")
	if err := os.RemoveAll(f.plugin); err != nil {
		t.Fatal(err)
	}
	f.reg = f.registry(next)
	f.sync(SyncOptions{})
	if got := read(t, filepath.Join(f.agentsHome, "pskill", "SKILL.md")); !strings.Contains(got, "v2") {
		t.Errorf("plugin update not followed: %q", got)
	}

	man, err := LoadManifest(f.l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	man.Plugins.Disabled = []string{"kit"}
	if err := man.Save(f.l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	for _, p := range []string{filepath.Join(f.agentsHome, "pskill"), filepath.Join(f.codex, "agents", "pagent.toml"), filepath.Join(f.oc, "commands", "pcmd.md")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s survived disabling the plugin", p)
		}
	}
	if strings.Contains(read(t, filepath.Join(f.codex, "hooks.json")), "CLAUDE_PLUGIN_ROOT") {
		t.Error("plugin hook survived disabling the plugin")
	}
}

// An agent shared without its tool list or sandbox runs with full access in
// the other CLIs; that must not happen silently.
func TestAdoptingARestrictedAgentNamesWhatTheOthersLose(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, filepath.Join(f.codex, "agents", "ro.toml"), "name = \"ro\"\ndescription = \"read only\"\ndeveloper_instructions = \"Look.\\n\"\nsandbox_mode = \"read-only\"\n")
	rep := f.sync(SyncOptions{})
	for _, want := range []string{"plan", "without tools", "ro", "without sandbox_mode"} {
		if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, want) }) {
			t.Errorf("no note naming %q:\n%s", want, strings.Join(rep.Notes, "\n"))
		}
	}
}

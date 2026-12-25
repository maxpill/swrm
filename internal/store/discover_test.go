// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// writeSkillDir creates a skill outside the store, the way a CLI's own
// skills dir holds one.
func writeSkillDir(t *testing.T, dir, name, body string) string {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func names(items []Adoptable) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Kind+":"+it.Name)
	}
	return out
}

func TestDiscoverFindsSkillsTheStoreDoesNotHave(t *testing.T) {
	l := testLayout(t)
	cliSkills := t.TempDir()
	writeSkillDir(t, cliSkills, "release-scout", "# scout\n")

	// A skill already in the store, linked out the way SyncSkills does it:
	// swrm's own work is not a discovery.
	addSkill(t, l, "flutter-bloc")
	if err := os.Symlink(filepath.Join(l.SkillsDir(), "flutter-bloc"),
		filepath.Join(cliSkills, "flutter-bloc")); err != nil {
		t.Fatal(err)
	}
	// A directory that is not a skill at all.
	if err := os.MkdirAll(filepath.Join(cliSkills, "not-a-skill"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := l.Discover("claude", adapter.ConfigTargets{SkillsDir: cliSkills})
	if len(got) != 1 || got[0].Name != "release-scout" {
		t.Fatalf("discovered %v, want just the foreign skill", names(got))
	}
	if got[0].CLI != "claude" || got[0].Kind != "skill" {
		t.Errorf("got %+v", got[0])
	}
}

// A CLI-side directory whose name the store already uses is not adoptable:
// adopting would have to overwrite the store's copy. It is reported, with a
// Skip reason, as a local edit that is not shared.
func TestDiscoverSkipsNamesTheStoreAlreadyHas(t *testing.T) {
	l := testLayout(t)
	addSkill(t, l, "brainstorming")
	cliSkills := t.TempDir()
	writeSkillDir(t, cliSkills, "brainstorming", "# a different version\n")

	got := l.Discover("codex", adapter.ConfigTargets{SkillsDir: cliSkills})
	if len(got) != 1 || got[0].Skip == "" {
		t.Errorf("discovered %v, want one skipped local edit", names(got))
	}
}

func TestDiscoverFindsForeignJSONMCPServers(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(cfg, []byte(`{"mcpServers": {
	  "tavily":    {"command": "npx", "args": ["-y", "tavily-mcp"], "env": {"TAVILY_API_KEY": "${TAVILY_API_KEY}"}},
	  "context7":  {"url": "https://mcp.context7.com/mcp"},
	  "swrm-owned":{"command": "x", "_swrm_managed": true}
	}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}

	got := l.Discover("cursor", adapter.ConfigTargets{MCP: spec})
	if len(got) != 2 {
		t.Fatalf("discovered %v, want tavily and context7", names(got))
	}
	byName := map[string]Adoptable{}
	for _, it := range got {
		byName[it.Name] = it
	}
	if def := byName["tavily"].def; def.Command != "npx" || len(def.Args) != 2 {
		t.Errorf("tavily = %+v", def)
	}
	// Secrets stay where they are: the store records the variable name only.
	if def := byName["tavily"].def; len(def.Env) != 1 || def.Env[0] != "TAVILY_API_KEY" {
		t.Errorf("env = %v, want the name only", def.Env)
	}
	if data, _ := os.ReadFile(cfg); !strings.Contains(string(data), "${TAVILY_API_KEY}") {
		t.Error("discovery modified the CLI's config")
	}
	if byName["context7"].def.URL == "" {
		t.Error("remote server lost its url")
	}
}

// OpenCode's config only looks like the shared mcpServers shape. Read as if
// it were one, every server comes back with no command — and an empty
// definition adopted into the store gets materialized into every other CLI.
func TestDiscoverReadsOpenCodesOwnShape(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(cfg, []byte(`{"mcp": {
	  "apollo-io": {"type": "local", "enabled": true,
	    "command": ["node", "/opt/apollo/index.js"],
	    "environment": {"APOLLO_API_KEY": "{env:APOLLO_API_KEY}"}}
	}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPOpenCodeJSON, ServersKey: "mcp"}

	got := l.Discover("opencode", adapter.ConfigTargets{MCP: spec})
	if len(got) != 1 {
		t.Fatalf("discovered %v, want apollo-io", names(got))
	}
	def := got[0].def
	if def.Command != "node" {
		t.Errorf("Command = %q, want the argv array's first element", def.Command)
	}
	if len(def.Args) != 1 || def.Args[0] != "/opt/apollo/index.js" {
		t.Errorf("Args = %v, want the rest of the argv array", def.Args)
	}
	if len(def.Env) != 1 || def.Env[0] != "APOLLO_API_KEY" {
		t.Errorf("Env = %v, want the name from \"environment\"", def.Env)
	}
}

// A server nothing could be understood from must not reach the store: it
// would be materialized into every other CLI as an entry that cannot run.
func TestDiscoverSkipsServersItCannotRun(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(cfg, []byte(`{"mcpServers": {
	  "mystery": {"someFutureKey": true},
	  "usable":  {"command": "real-server"}
	}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}

	got := l.Discover("cursor", adapter.ConfigTargets{MCP: spec})
	if len(got) != 1 || got[0].Name != "usable" {
		t.Fatalf("discovered %v, want only the runnable one", names(got))
	}
}

// Materializing into OpenCode has to produce entries OpenCode actually
// loads: argv array, "{env:VAR}" references, type and enabled.
func TestSyncMCPWritesOpenCodesShape(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"tavily": {Command: "tavily-mcp", Args: []string{"tavily"}, Env: []string{"TAVILY_API_KEY"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVILY_API_KEY", "a-real-secret")

	cfg := filepath.Join(t.TempDir(), "opencode.json")
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: cfg, Format: adapter.MCPOpenCodeJSON, ServersKey: "mcp",
	}}
	if _, _, _, err := l.SyncMCP("opencode", targets, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCP map[string]struct {
			Type        string            `json:"type"`
			Enabled     bool              `json:"enabled"`
			Command     []string          `json:"command"`
			Environment map[string]string `json:"environment"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got, ok := doc.MCP["tavily"]
	if !ok {
		t.Fatalf("tavily not written:\n%s", raw)
	}
	if got.Type != "local" || !got.Enabled {
		t.Errorf("type=%q enabled=%v — OpenCode ignores entries without both", got.Type, got.Enabled)
	}
	if len(got.Command) != 2 || got.Command[0] != "tavily-mcp" || got.Command[1] != "tavily" {
		t.Errorf("command = %v, want one argv array", got.Command)
	}
	if got.Environment["TAVILY_API_KEY"] != "{env:TAVILY_API_KEY}" {
		t.Errorf("environment = %v, want an {env:…} reference", got.Environment)
	}
	// OpenCode resolves the reference itself, so the secret must not be here.
	if strings.Contains(string(raw), "a-real-secret") {
		t.Error("the secret value was written into the config")
	}
}

// Codex keeps MCP servers in TOML, where swrm's own entries live inside a
// marker block. Everything outside it is the user's.
func TestDiscoverFindsCodexTOMLServersOutsideTheBlock(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	body := "[mcp_servers.mine]\ncommand = \"my-server\"\n\n" +
		TOMLMarkers.Start + "\n[mcp_servers.managed]\ncommand = \"x\"\n" + TOMLMarkers.End + "\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPTOMLTable}

	got := l.Discover("codex", adapter.ConfigTargets{MCP: spec})
	if len(got) != 1 || got[0].Name != "mine" {
		t.Fatalf("discovered %v, want just the hand-written server", names(got))
	}
}

func TestAdoptCopiesContentIntoTheStore(t *testing.T) {
	l := testLayout(t)
	cliSkills := t.TempDir()
	writeSkillDir(t, cliSkills, "release-scout", "# scout\nthe body\n")
	cfg := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(cfg, []byte(`{"mcpServers":{"tavily":{"command":"npx"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := adapter.ConfigTargets{
		SkillsDir: cliSkills,
		MCP:       adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"},
	}

	adopted, err := l.Adopt(l.Discover("claude", targets))
	if err != nil {
		t.Fatal(err)
	}
	if len(adopted) != 2 {
		t.Fatalf("adopted %v, want both", names(adopted))
	}

	// The store must own the content, not point at the CLI's directory: the
	// CLI can be uninstalled.
	body, err := os.ReadFile(filepath.Join(l.SkillsDir(), "release-scout", "SKILL.md"))
	if err != nil {
		t.Fatalf("skill not copied into the store: %v", err)
	}
	if string(body) != "# scout\nthe body\n" {
		t.Errorf("copied body = %q", body)
	}
	if st, err := os.Lstat(filepath.Join(l.SkillsDir(), "release-scout")); err != nil ||
		st.Mode()&os.ModeSymlink != 0 {
		t.Error("the store holds a symlink, not the skill")
	}

	defs, err := l.LoadMCPDefs()
	if err != nil || defs.Servers["tavily"].Command != "npx" {
		t.Errorf("mcp defs = %+v (%v)", defs, err)
	}

	// Adopting twice must not error or duplicate — the same items are
	// rediscovered every sync until they land.
	if again := l.Discover("claude", targets); len(again) != 0 {
		t.Errorf("still discoverable after adoption: %v", names(again))
	}
}

func TestSameFileSeesThroughSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(real, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if !SameFile(real, link) {
		t.Error("a symlink to the rules file was not recognised as the same file")
	}
	other := filepath.Join(dir, "other.md")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if SameFile(real, other) {
		t.Error("two files with identical contents are not the same file")
	}
	if SameFile(real, "") || SameFile("", real) {
		t.Error("an absent path matched")
	}
}

func TestDiscoverFindsClaudeCodeJSONServers(t *testing.T) {
	l := testLayout(t)
	target := filepath.Join(t.TempDir(), "claude.json")
	_ = os.WriteFile(target, []byte(`{"mcpServers":{"hand":{"type":"stdio","command":"hand-mcp"}}}`), 0o600)
	got := l.Discover("claude", adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers",
	}})
	if strings.Join(names(got), ",") != "mcp:hand" {
		t.Errorf("Discover = %v, want mcp:hand", names(got))
	}
}

func TestAdoptNeverReplacesASymlinkedSkillsSource(t *testing.T) {
	l := testLayout(t)
	src := writeSkillDir(t, t.TempDir(), "myskill", "# mine\n")
	cliSkills := t.TempDir()
	entry := filepath.Join(cliSkills, "myskill")
	if err := os.Symlink(src, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Adopt(l.Discover("claude", adapter.ConfigTargets{SkillsDir: cliSkills})); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		t.Fatalf("adopt replaced the symlink's source directory %s", src)
	}
	if _, err := os.Stat(filepath.Join(l.SkillsDir(), "myskill", "SKILL.md")); err != nil {
		t.Errorf("skill not copied into the store: %v", err)
	}
}

func TestAdoptConvertsARealSkillDirIntoALink(t *testing.T) {
	l := testLayout(t)
	cliSkills := t.TempDir()
	entry := writeSkillDir(t, cliSkills, "realskill", "# real\n")
	if _, err := l.Adopt(l.Discover("claude", adapter.ConfigTargets{SkillsDir: cliSkills})); err != nil {
		t.Fatal(err)
	}
	if owned, _ := l.ownsLink(entry); !owned {
		t.Errorf("adopted real dir %s was not converted into a store link", entry)
	}
}

func discoverMCPFile(t *testing.T, format adapter.MCPFormat, key, body string) []Adoptable {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "cfg")
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := adapter.MCPConfigSpec{Path: cfg, Format: format, ServersKey: key}
	return testLayout(t).Discover("cli", adapter.ConfigTargets{MCP: spec})
}

func TestDiscoverIgnoresDisabledJSONServers(t *testing.T) {
	for _, format := range []adapter.MCPFormat{adapter.MCPJSONServers, adapter.MCPClaudeCodeJSON, adapter.MCPOpenCodeJSON} {
		got := discoverMCPFile(t, format, "mcpServers", `{"mcpServers": {
		  "off-a": {"command": "a", "disabled": true},
		  "off-b": {"command": "b", "enabled": false},
		  "on":    {"command": "c"}
		}}`)
		if len(got) != 1 || got[0].Name != "on" {
			t.Errorf("format %v: discovered %v, want only the enabled server", format, names(got))
		}
	}
}

func TestDiscoverIgnoresDisabledCodexServers(t *testing.T) {
	got := discoverMCPFile(t, adapter.MCPTOMLTable, "mcp_servers",
		"[mcp_servers.off]\ncommand = \"a\"\nenabled = false\n\n[mcp_servers.on]\ncommand = \"b\"\n")
	if len(got) != 1 || got[0].Name != "on" {
		t.Fatalf("discovered %v, want only the enabled server", names(got))
	}
}

func TestDiscoverDoesNotAdoptJSONServersWithUnmodelledSettings(t *testing.T) {
	got := discoverMCPFile(t, adapter.MCPJSONServers, "mcpServers", `{"mcpServers": {
	  "cwd":     {"command": "a", "cwd": "/work"},
	  "literal": {"command": "b", "env": {"KEY": "plain-secret"}},
	  "header":  {"url": "https://x", "headers": {"X-Team": "t"}},
	  "plain":   {"command": "c", "env": {"KEY": "${KEY}"}}
	}}`)
	var skipped []string
	for _, it := range got {
		if it.Skip != "" {
			skipped = append(skipped, it.Name)
		} else if it.Name != "plain" {
			t.Errorf("%s would be adopted", it.Name)
		}
	}
	slices.Sort(skipped)
	if !slices.Equal(skipped, []string{"cwd", "header", "literal"}) {
		t.Errorf("skipped %v", skipped)
	}
	if len(got) != 4 {
		t.Errorf("discovered %v", names(got))
	}
}

func TestDiscoverDoesNotAdoptCodexServersWithUnmodelledSettings(t *testing.T) {
	got := discoverMCPFile(t, adapter.MCPTOMLTable, "mcp_servers",
		"[mcp_servers.cwd]\ncommand = \"a\"\ncwd = \"/work\"\n\n"+
			"[mcp_servers.literal]\ncommand = \"b\"\nenv = { KEY = \"plain-secret\" }\n\n"+
			"[mcp_servers.plain]\ncommand = \"c\"\nenv_vars = [\"KEY\"]\n")
	for _, it := range got {
		if (it.Name == "plain") != (it.Skip == "") {
			t.Errorf("%s: Skip = %q", it.Name, it.Skip)
		}
	}
	if len(got) != 3 {
		t.Errorf("discovered %v", names(got))
	}
}

func TestAdoptSkipsUnmodelledServers(t *testing.T) {
	l := testLayout(t)
	cfg := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(cfg, []byte(`{"mcpServers":{"cwd":{"command":"a","cwd":"/w"}}}`), 0o644)
	targets := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
	adopted, err := l.Adopt(l.Discover("cursor", targets))
	if err != nil || len(adopted) != 0 {
		t.Fatalf("adopted %v, %v", names(adopted), err)
	}
	if defs, _ := l.LoadMCPDefs(); len(defs.Servers) != 0 {
		t.Errorf("store has %v", defs.Servers)
	}
}

func TestSameFileDanglingSymlinkMatchesItsTarget(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "claude", "CLAUDE.md")
	link := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink("claude/CLAUDE.md", link); err != nil {
		t.Fatal(err)
	}
	if !SameFile(link, real) || !SameFile(real, link) {
		t.Error("a symlink whose target is temporarily missing was not matched to its target")
	}
	if SameFile(link, filepath.Join(dir, "other.md")) {
		t.Error("dangling link matched an unrelated path")
	}
}

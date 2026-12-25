// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Claude plugin, a Claude command and an agy agent reach every other CLI in
// its own format, through the real adapters' paths, and a second sync is a
// no-op.
func TestSyncCarriesPluginsCommandsAndAgents(t *testing.T) {
	h := newHome(t)
	root := h.path(".claude", "plugins", "cache", "mkt", "kit", "1.0.0")
	h.write(filepath.Join(".claude", "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"kit@mkt":[{"scope":"user","installPath":"`+root+`"}]}}`)
	h.write(filepath.Join(".claude", "settings.json"), `{"enabledPlugins":{"kit@mkt":true}}`)
	rel := func(parts ...string) string {
		return filepath.Join(append([]string{".claude", "plugins", "cache", "mkt", "kit", "1.0.0"}, parts...)...)
	}
	h.write(rel("skills", "kit-skill", "SKILL.md"), "---\nname: kit-skill\ndescription: from the plugin\n---\nbody\n")
	h.write(rel("commands", "kit-cmd.md"), "---\ndescription: plugin command\n---\nDo the thing\n")
	h.write(rel("agents", "kit-agent.md"), "---\nname: kit-agent\ndescription: plugin agent\ntools: Read\n---\nAgent body\n")
	h.write(rel("hooks", "hooks.json"), `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/start"}]}]}}`)
	h.write(filepath.Join(".claude", "commands", "mine.md"), "---\ndescription: mine\n---\nMine\n")
	h.write(filepath.Join(".gemini", "config", "agents", "planner", "agent.md"), "---\nname: planner\ndescription: plans\nmodel: pro\n---\nPlan.\n")

	h.mustRun("sync")

	if !isSymlink(t, h.path(".agents", "skills", "kit-skill")) {
		t.Error("plugin skill not linked for codex")
	}
	if _, err := os.Lstat(h.path(".claude", "skills", "kit-skill")); err == nil {
		t.Error("plugin skill linked back into claude, which loads it natively")
	}
	if body := readFile(t, h.path(".config", "opencode", "commands", "kit-cmd.md")); !strings.Contains(body, "Do the thing") {
		t.Errorf("opencode plugin command: %q", body)
	}
	if body := readFile(t, h.path(".config", "opencode", "commands", "mine.md")); !strings.Contains(body, "Mine") {
		t.Errorf("opencode claude command: %q", body)
	}
	if body := readFile(t, h.path(".agents", "skills", "mine", "SKILL.md")); !strings.Contains(body, "disable-model-invocation: true") {
		t.Errorf("codex command skill: %q", body)
	}
	if body := readFile(t, h.path(".codex", "agents", "kit-agent.toml")); !strings.Contains(body, `developer_instructions = "Agent body\n"`) {
		t.Errorf("codex agent: %q", body)
	}
	if body := readFile(t, h.path(".gemini", "config", "agents", "kit-agent", "agent.md")); !strings.Contains(body, "subagent: true") {
		t.Errorf("agy agent: %q", body)
	}
	if body := readFile(t, h.path(".claude", "agents", "planner.md")); !strings.Contains(body, "Plan.") || strings.Contains(body, "model: pro") {
		t.Errorf("claude agent from agy: %q", body)
	}
	if body := readFile(t, h.path(".gemini", "config", "agents", "planner", "agent.md")); body != "---\nname: planner\ndescription: plans\nmodel: pro\n---\nPlan.\n" {
		t.Errorf("agy's own agent was rewritten: %q", body)
	}
	if body := readFile(t, h.path(".codex", "hooks.json")); !strings.Contains(body, "CLAUDE_PLUGIN_ROOT=") {
		t.Errorf("codex hooks: %s", body)
	}
	if out := h.mustRun("sync"); !strings.Contains(out, "already in sync") {
		t.Errorf("second sync was not a no-op:\n%s", out)
	}
	out, _, _ := h.run("doctor")
	for _, line := range strings.Split(out, "\n") {
		if (strings.Contains(line, "commands") || strings.Contains(line, "agents") || strings.Contains(line, "plugins")) && strings.Contains(line, "⚠") {
			t.Errorf("doctor warns after a sync: %s", line)
		}
	}
}

// An agent edited in Codex's TOML reaches the store and every other CLI
// before the next launch, which then has nothing left to sync.
func TestAgentEditedInOneCLIReachesTheOthersAtLaunch(t *testing.T) {
	h := newHome(t)
	store := h.write(".config/swrm/store/agents/reader.md", "---\nname: reader\ntools: Read, Grep\ndescription: Reads\n---\nRead it.\n")
	h.mustRun("sync")
	codex := readFile(t, h.path(".codex", "agents", "reader.toml"))
	edited := strings.NewReplacer(`"Reads"`, `"Reads more"`, "Read it.", "Read all of it.").Replace(codex)
	h.write(".codex/agents/reader.toml", edited)

	_, errOut, code := h.run("claude")
	if code != 0 || !strings.Contains(errOut, "config synced") {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	if got := readFile(t, store); got != "---\nname: reader\ntools: Read, Grep\ndescription: Reads more\n---\nRead all of it.\n" {
		t.Errorf("store = %q", got)
	}
	for _, p := range []string{".claude/agents/reader.md", ".config/opencode/agents/reader.md", ".gemini/config/agents/reader/agent.md", ".codex/agents/reader.toml"} {
		if got := readFile(t, h.path(p)); !strings.Contains(got, "Reads more") || !strings.Contains(got, "Read all of it.") {
			t.Errorf("%s = %q", p, got)
		}
	}
	if _, errOut, _ := h.run("claude"); strings.Contains(errOut, "config sync") {
		t.Errorf("the next launch still had something to sync:\n%s", errOut)
	}
}

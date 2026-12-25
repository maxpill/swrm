// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

// adoptCheck names what this CLI has and the store doesn't — every other CLI
// is missing it. A warning only: adopting stays an explicit choice.
func adoptCheck(l store.Layout, cliID string, t adapter.ConfigTargets) *Check {
	found := slices.DeleteFunc(l.Discover(cliID, t), func(it store.Adoptable) bool { return it.Skip != "" })
	if len(found) == 0 {
		return nil
	}
	names := make([]string, len(found))
	for i, it := range found {
		names[i] = it.Kind + " " + it.Name
	}
	return &Check{CLI: cliID, Name: "not shared", Status: Warn,
		Detail: fmt.Sprintf("%s — only here; `swrm sync --adopt` shares it", strings.Join(names, ", "))}
}

// projectScopeCheck lists MCP servers Claude holds per project, which
// sync reports but never adopts.
func projectScopeCheck(cliID string, t adapter.ConfigTargets) *Check {
	n := store.ClaudeProjectScopeServers(t.MCP)
	if n == 0 {
		return nil
	}
	return &Check{CLI: cliID, Name: "project scope", Status: Skip,
		Detail: fmt.Sprintf("%d servers in Claude project scope aren't shared — `claude mcp add -s user` or `swrm mcp add`", n)}
}

// skillLinkCheck verifies every enabled store skill is linked and resolves.
func skillLinkCheck(l store.Layout, cliID string, t adapter.ConfigTargets, m *store.Manifest) Check {
	if t.SkillsDir == "" {
		return Check{CLI: cliID, Name: "skills", Status: Skip, Detail: "unsupported"}
	}
	skills, err := l.Skills()
	if err != nil {
		return Check{CLI: cliID, Name: "skills", Status: Fail, Detail: err.Error()}
	}
	// Distinguish what swrm actually manages from what merely exists under
	// the same name. Reporting a hand-made directory as "linked" implies
	// swrm is keeping it in sync when it is deliberately leaving it alone.
	linked, foreign, missing, broken := 0, 0, 0, 0
	bundled := store.BuiltinSkills(t.BuiltinSkillsDir)
	for _, name := range skills {
		if !m.Skills.Enabled(cliID, name) || bundled[name] {
			continue
		}
		link := filepath.Join(t.SkillsDir, name)
		if _, err := os.Lstat(link); err != nil {
			missing++
			continue
		}
		owned, _ := l.OwnsLink(link)
		if !owned {
			foreign++
			continue
		}
		if _, err := os.Stat(link); err != nil {
			broken++
			continue
		}
		linked++
	}

	detail := fmt.Sprintf("%d linked", linked)
	if foreign > 0 {
		detail += fmt.Sprintf(", %d yours (left alone)", foreign)
	}
	switch {
	case broken > 0:
		return Check{CLI: cliID, Name: "skills", Status: Fail,
			Detail:    fmt.Sprintf("%d broken links — run `swrm sync`", broken),
			Treatment: TreatmentSync}
	case missing > 0:
		return Check{CLI: cliID, Name: "skills", Status: Warn,
			Detail:    detail + fmt.Sprintf(", %d not linked — run `swrm sync`", missing),
			Treatment: TreatmentSync}
	}
	return Check{CLI: cliID, Name: "skills", Status: OK, Detail: detail}
}

// itemsCheck reports how a CLI holds the store's commands or agents.
func itemsCheck(l store.Layout, lock *store.Lock, kind, cliID string, t adapter.ConfigTargets, m *store.Manifest) Check {
	name := kind + "s"
	managed, foreign, missing, stale, ok := l.ItemStatus(kind, cliID, t, m, lock)
	if !ok {
		return Check{CLI: cliID, Name: name, Status: Skip, Detail: "unsupported"}
	}
	detail := fmt.Sprintf("%d written", managed)
	if kind == "command" && t.Commands.Format == adapter.CommandsAsSkills {
		detail = fmt.Sprintf("%d as skills", managed)
	}
	if foreign > 0 {
		detail += fmt.Sprintf(", %d yours (left alone)", foreign)
	}
	if missing > 0 {
		detail += fmt.Sprintf(", %d missing", missing)
	}
	if stale > 0 {
		detail += fmt.Sprintf(", %d stale", stale)
	}
	if missing+stale > 0 {
		return Check{CLI: cliID, Name: name, Status: Warn,
			Detail:    detail + " — run `swrm sync`",
			Treatment: TreatmentSync}
	}
	return Check{CLI: cliID, Name: name, Status: OK, Detail: detail}
}

// pluginsCheck lists the plugins shared from plugin-source CLIs, and warns
// about store skills that freeze a plugin's skill at an old version.
// installed is what sync materializes into, so the warning is one sync can clear.
func pluginsCheck(l store.Layout, pc store.PluginContents, m *store.Manifest, installed []adapter.Adapter) Check {
	if len(pc.Plugins) == 0 {
		return Check{Name: "plugins", Status: Skip, Detail: "none enabled"}
	}
	var names []string
	for _, p := range pc.Plugins {
		names = append(names, p.Name)
	}
	detail := fmt.Sprintf("%d shared (%s)", len(names), strings.Join(names, ", "))
	var gone, unlinked []string
	for _, p := range pc.Plugins {
		if _, err := os.Stat(p.Root); err != nil {
			gone = append(gone, p.Name)
			continue
		}
		link := l.PluginLink(p.Name)
		target, err := os.Readlink(link)
		if _, serr := os.Stat(link); err != nil || serr != nil || target != p.Root {
			unlinked = append(unlinked, p.Name)
		}
	}
	if len(gone) > 0 {
		return Check{Name: "plugins", Status: Warn,
			Detail: detail + fmt.Sprintf("; install dir of %s is gone — reinstall in Claude Code (/plugin)", strings.Join(gone, ", "))}
	}
	if len(unlinked) > 0 {
		return Check{Name: "plugins", Status: Warn,
			Detail: detail + fmt.Sprintf("; store link for %s missing, broken or behind the install — run `swrm sync`",
				strings.Join(unlinked, ", ")),
			Treatment: TreatmentSync}
	}
	if shadowed := l.ShadowedPluginSkills(pc, m, installed); len(shadowed) > 0 {
		return Check{Name: "plugins", Status: Warn,
			Detail: detail + fmt.Sprintf("; %d store skill(s) shadow a plugin's live copy (%s) — `swrm skill remove` them or `swrm sync --reconcile`",
				len(shadowed), strings.Join(shadowed, ", "))}
	}
	return Check{Name: "plugins", Status: OK, Detail: detail}
}

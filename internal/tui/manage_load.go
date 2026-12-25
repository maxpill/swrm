// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

func readSkillDescription(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	content := string(data)
	if !strings.HasPrefix(content, "---") {
		return ""
	}
	parts := strings.SplitN(content[3:], "---", 2)
	if len(parts) < 2 {
		return ""
	}
	for _, line := range strings.Split(parts[0], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "description:") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "description:"))
			return strings.Trim(val, "\"'")
		}
	}
	return ""
}

// load stamps the store reload cmd ends in with a new generation, so only the
// latest one lands.
func (m *manageScreen) load(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	m.loadGen++
	gen := m.loadGen
	return func() tea.Msg {
		msg := cmd()
		if loaded, ok := msg.(manageLoadedMsg); ok {
			loaded.gen = gen
			return loaded
		}
		return msg
	}
}

// loadManageCmd reads the canonical store off the paint path.
func loadManageCmd() tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		if err := l.Init(); err != nil {
			return manageLoadedMsg{err: err}
		}
		man, err := store.LoadManifest(l.ManifestPath())
		if err != nil {
			return manageLoadedMsg{err: err}
		}
		var out [manageTabCount][]manageItem
		var loadErrs []error

		skills, err := l.Skills()
		if err != nil {
			loadErrs = append(loadErrs, err)
		}
		for _, s := range skills {
			skillPath := l.SkillPath(s)
			desc := readSkillDescription(skillPath)
			detail := desc
			if detail == "" {
				detail = "skill"
			}
			out[tabSkills] = append(out[tabSkills], manageItem{
				name:        s,
				enabled:     man.Skills.Enabled("", s),
				detail:      detail,
				description: desc,
				path:        skillPath,
			})
		}
		if defs, err := l.LoadMCPDefs(); err != nil {
			loadErrs = append(loadErrs, err)
		} else {
			for _, name := range slices.Sorted(maps.Keys(defs.Servers)) {
				d := defs.Servers[name]
				target := d.URL
				if target == "" {
					target = strings.TrimSpace(d.Command + " " + strings.Join(d.Args, " "))
				}
				defCopy := d
				out[tabMCP] = append(out[tabMCP], manageItem{
					name:    name,
					detail:  target,
					enabled: man.MCP.Enabled("", name),
					mcpDef:  &defCopy,
					path:    l.MCPFile(),
				})
			}
		}
		var snapshot *hooks.Policy
		if p, err := hooks.Load(l.HookPolicyPath()); err != nil {
			loadErrs = append(loadErrs, err)
		} else {
			snapshot = p
			for _, r := range p.Rules {
				ruleCopy := r
				out[tabHooks] = append(out[tabHooks], manageItem{
					name:     r.ID,
					enabled:  true,
					detail:   fmt.Sprintf("%s · %s", r.Decision, strings.Join(r.Match, " ")),
					hookRule: &ruleCopy,
					path:     l.HookPolicyPath(),
				})
			}
		}
		// Memory topics
		if topics, err := l.MemoryTopics(); err != nil {
			loadErrs = append(loadErrs, err)
		} else {
			for _, top := range topics {
				detail := fmt.Sprintf("[%s] · %d lines", top.Type, top.LineCount)
				if top.HasOpenThreads {
					detail += " · open threads"
				}
				preview := ""
				if data, err := os.ReadFile(top.Path); err == nil {
					preview = string(data)
					if r := []rune(preview); len(r) > 1000 {
						preview = string(r[:1000]) + "\n..."
					}
				}
				out[tabMemory] = append(out[tabMemory], manageItem{
					name:        top.Name,
					detail:      detail,
					enabled:     true,
					path:        top.Path,
					description: top.Description,
					preview:     preview,
				})
			}
		}

		for _, kind := range []struct {
			tab     manageTab
			names   func() ([]string, error)
			path    func(string) string
			toggles store.SectionToggles
		}{{tabCommands, l.Commands, l.CommandPath, man.Commands}, {tabAgents, l.Agents, l.AgentPath, man.Agents}} {
			names, err := kind.names()
			if err != nil {
				loadErrs = append(loadErrs, err)
			}
			for _, n := range names {
				desc := readSkillDescription(kind.path(n))
				detail := desc
				if detail == "" {
					detail = strings.TrimSuffix(kind.tab.String(), "s")
				}
				out[kind.tab] = append(out[kind.tab], manageItem{
					name: n, enabled: kind.toggles.Enabled("", n), detail: detail, description: desc, path: kind.path(n),
				})
			}
		}
		if plugins, err := l.LinkedPlugins(); err != nil {
			loadErrs = append(loadErrs, err)
		} else {
			for _, p := range plugins {
				out[tabPlugins] = append(out[tabPlugins], manageItem{
					name: p.Name, enabled: man.Plugins.Enabled("", p.Name), detail: filepath.Base(p.Root), path: p.Root,
				})
			}
		}

		return manageLoadedMsg{items: out, autoSync: l.AutoSync(man), policySnapshot: snapshot, loadErr: errors.Join(loadErrs...)}
	}
}

// toggleCmd flips an item's enabled flag in the manifest.
// It runs under the sync lock, like every store mutation: a background sync
// or a second press in flight would otherwise save over it.
func toggleCmd(tab manageTab, name string) tea.Cmd {
	if !tab.toggleable() {
		return nil
	}
	return func() tea.Msg {
		l := store.Default()
		err := l.Locked(context.Background(), func() error {
			man, err := store.LoadManifest(l.ManifestPath())
			if err != nil {
				return err
			}
			section := map[manageTab]*store.SectionToggles{
				tabSkills: &man.Skills, tabMCP: &man.MCP, tabCommands: &man.Commands, tabAgents: &man.Agents, tabPlugins: &man.Plugins,
			}[tab]
			section.Disabled = toggleIn(section.Disabled, name)
			return man.Save(l.ManifestPath())
		})
		if err != nil {
			return manageLoadedMsg{err: err}
		}
		return loadManageCmd()()
	}
}

func toggleIn(list []string, name string) []string {
	if i := slices.Index(list, name); i >= 0 {
		return slices.Delete(list, i, i+1)
	}
	return append(list, name)
}

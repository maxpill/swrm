// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// pluginItem is one skill, command or agent a plugin ships. Path is reached
// through the plugin's stable link in the store, never its versioned install
// dir, so links made from it survive a plugin update.
type pluginItem struct {
	Plugin string
	Name   string
	Path   string
}

// pluginHook is one hook group a plugin registers for an event.
type pluginHook struct {
	Plugin  string
	Event   string
	Matcher string
	Command string
	Timeout any
}

// PluginContents is what the enabled plugins of the plugin-source CLIs ship,
// in Claude Code's plugin layout.
type PluginContents struct {
	Plugins  []adapter.Plugin
	Skills   []pluginItem
	Commands []pluginItem
	Agents   []pluginItem
	MCP      map[string]pluginMCP
	Hooks    []pluginHook
	// Notes are parts that cannot travel: a bad name, a server holding
	// literal secrets, an unreadable manifest.
	Notes []string
}

type pluginMCP struct {
	Plugin string
	Def    MCPDef
}

// pluginSources lists the plugins enabled in every default-home CLI that has
// a plugin system. A profile home loads its own plugins natively and is never
// a source for the others.
func pluginSources(installed []adapter.Installed) (_ []adapter.Plugin, _ []string, unread bool) {
	var out []adapter.Plugin
	var notes []string
	seen := map[string]bool{}
	for _, in := range installed {
		if isProfile(in.Adapter) {
			continue
		}
		src, ok := in.Adapter.(adapter.PluginSource)
		if !ok {
			continue
		}
		plugins, err := src.Plugins()
		if err != nil {
			notes = append(notes, fmt.Sprintf("%-12s plugins not read: %v", in.Adapter.Info().ID, err))
			unread = true
			continue
		}
		for _, p := range plugins {
			if seen[p.Name] {
				notes = append(notes, fmt.Sprintf("%-12s plugin %q is enabled twice — shared from %s only", in.Adapter.Info().ID, p.Name, out[slices.IndexFunc(out, func(o adapter.Plugin) bool { return o.Name == p.Name })].Root))
				continue
			}
			if !ValidSkillName(p.Name) {
				notes = append(notes, fmt.Sprintf("%-12s plugin %q not shared: not a usable name", in.Adapter.Info().ID, p.Name))
				continue
			}
			seen[p.Name] = true
			out = append(out, p)
		}
	}
	return out, notes, unread
}

// nativePlugins is the set of plugins a target loads on its own, so nothing
// from them is materialized into it. ok is false when the list could not be
// read: unknown, so nothing is materialized from any plugin.
func nativePlugins(a adapter.Adapter) (_ map[string]bool, ok bool) {
	if p, ok := a.(profileAdapter); ok {
		a = p.Adapter
	}
	src, isSource := a.(adapter.PluginSource)
	if !isSource {
		return nil, true
	}
	plugins, err := src.Plugins()
	if err != nil {
		return nil, false
	}
	out := map[string]bool{}
	for _, p := range plugins {
		out[p.Name] = true
	}
	return out, true
}

// nativeOrUnread: the target loads plugin itself, or its list is unknown.
func nativeOrUnread(a adapter.Adapter, plugin string) bool {
	native, ok := nativePlugins(a)
	return !ok || native[plugin]
}

// PluginLink is the stable path for a plugin's current install.
func (l Layout) PluginLink(name string) string { return filepath.Join(l.PluginsDir(), name) }

// syncPluginLinks points one store link per plugin at its current install and
// removes the links of plugins that are gone or switched off.
func (l Layout) syncPluginLinks(plugins []adapter.Plugin, dryRun bool) ([]string, error) {
	var lines []string
	want := map[string]string{}
	for _, p := range plugins {
		want[p.Name] = p.Root
	}
	entries, err := os.ReadDir(l.PluginsDir())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		full := l.PluginLink(e.Name())
		target, err := os.Readlink(full)
		if err != nil {
			continue // not ours
		}
		root, keep := want[e.Name()]
		if keep && target == root {
			delete(want, e.Name())
			continue
		}
		if !dryRun {
			if err := os.Remove(full); err != nil {
				return lines, err
			}
		}
		if !keep {
			lines = append(lines, fmt.Sprintf("%-12s plugin      %-24s unlinked", "store", e.Name()))
		}
	}
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []error
	for _, name := range names {
		if !dryRun {
			if err := os.MkdirAll(l.PluginsDir(), 0o755); err != nil {
				return lines, err
			}
			// One blocked link must not keep every later plugin unlinked.
			if err := os.Symlink(want[name], l.PluginLink(name)); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		lines = append(lines, fmt.Sprintf("%-12s plugin      %-24s linked → %s", "store", name, want[name]))
	}
	return lines, errors.Join(errs...)
}

// pluginManifest is the part of .claude-plugin/plugin.json that moves
// components away from their default directories. Each field is a path, a
// list of paths, or (hooks, mcpServers) the content inline.
type pluginManifest struct {
	Skills     json.RawMessage `json:"skills"`
	Commands   json.RawMessage `json:"commands"`
	Agents     json.RawMessage `json:"agents"`
	Hooks      json.RawMessage `json:"hooks"`
	MCPServers json.RawMessage `json:"mcpServers"`
}

func rawPaths(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(raw, &many)
	return many
}

// pluginRel is a manifest path cleaned, and false when it leaves the plugin.
func pluginRel(rel string) (string, bool) {
	rel = filepath.Clean(rel)
	return rel, !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readPluginContents reads every plugin through its stable link. root is the
// real install dir, read when the link does not exist yet (a dry run).
func (l Layout) readPluginContents(plugins []adapter.Plugin) PluginContents {
	pc := PluginContents{Plugins: plugins, MCP: map[string]pluginMCP{}}
	for _, p := range plugins {
		link := l.PluginLink(p.Name)
		var man pluginManifest
		if data, err := os.ReadFile(filepath.Join(p.Root, ".claude-plugin", "plugin.json")); err == nil {
			if err := json.Unmarshal(data, &man); err != nil {
				pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s plugin %s: unreadable plugin.json: %v", "store", p.Name, err))
			}
		}
		paths := func(def string, raw json.RawMessage) []string {
			out := []string{def}
			for _, rel := range rawPaths(raw) {
				if rel, ok := pluginRel(rel); ok && !slices.Contains(out, rel) {
					out = append(out, rel)
				}
			}
			return out
		}
		add := func(dst *[]pluginItem, kind, name, rel string) {
			if !ValidSkillName(name) {
				pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s plugin %s %s %q not shared: not a usable name", "store", p.Name, kind, name))
				return
			}
			*dst = append(*dst, pluginItem{Plugin: p.Name, Name: name, Path: filepath.Join(link, rel)})
		}
		for _, rel := range paths("skills", man.Skills) {
			entries, _ := os.ReadDir(filepath.Join(p.Root, rel))
			for _, e := range entries {
				if _, err := os.Stat(filepath.Join(p.Root, rel, e.Name(), "SKILL.md")); err == nil {
					add(&pc.Skills, "skill", e.Name(), filepath.Join(rel, e.Name()))
				}
			}
		}
		for _, kind := range []struct {
			name string
			raw  json.RawMessage
			dst  *[]pluginItem
		}{{"commands", man.Commands, &pc.Commands}, {"agents", man.Agents, &pc.Agents}} {
			for _, rel := range paths(kind.name, kind.raw) {
				full := filepath.Join(p.Root, rel)
				if st, err := os.Stat(full); err == nil && !st.IsDir() {
					if strings.HasSuffix(rel, ".md") {
						add(kind.dst, strings.TrimSuffix(kind.name, "s"), strings.TrimSuffix(filepath.Base(rel), ".md"), rel)
					}
					continue
				}
				entries, _ := os.ReadDir(full)
				for _, e := range entries {
					if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
						add(kind.dst, strings.TrimSuffix(kind.name, "s"), strings.TrimSuffix(e.Name(), ".md"), filepath.Join(rel, e.Name()))
					}
				}
			}
		}
		l.readPluginMCP(&pc, p, link, man.MCPServers)
		l.readPluginHooks(&pc, p, link, man.Hooks)
	}
	return pc
}

func (l Layout) readPluginMCP(pc *PluginContents, p adapter.Plugin, link string, inline json.RawMessage) {
	var docs []json.RawMessage
	if data, err := os.ReadFile(filepath.Join(p.Root, ".mcp.json")); err == nil {
		docs = append(docs, data)
	}
	if len(inline) > 0 && inline[0] == '{' {
		docs = append(docs, inline)
	} else {
		for _, rel := range rawPaths(inline) {
			if rel, ok := pluginRel(rel); ok {
				if data, err := os.ReadFile(filepath.Join(p.Root, rel)); err == nil {
					docs = append(docs, data)
				}
			}
		}
	}
	for _, data := range docs {
		data = []byte(strings.ReplaceAll(string(data), "${CLAUDE_PLUGIN_ROOT}", link))
		var doc map[string]any
		if json.Unmarshal(data, &doc) != nil {
			pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s plugin %s: unreadable MCP config", "store", p.Name))
			continue
		}
		servers := doc
		if inner, ok := doc["mcpServers"].(map[string]any); ok {
			servers = inner
		}
		for name, v := range servers {
			entry, ok := v.(map[string]any)
			if !ok {
				continue
			}
			def := mcpDefFromJSON(entry)
			switch {
			case !ValidMCPName(name):
				pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s plugin %s mcp %q not shared: not a usable name", "store", p.Name, name))
			case def.Command == "" && def.URL == "":
			case !foreignMatchesStore(entry, def):
				pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s plugin %s mcp %s not shared: %s", "store", p.Name, name, unmodelledReason))
			default:
				if first, dup := pc.MCP[name]; dup {
					if first.Plugin != p.Name {
						pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s mcp         %-24s plugin %s's is shadowed by plugin %s's", "store", name, p.Name, first.Plugin))
					}
				} else {
					pc.MCP[name] = pluginMCP{Plugin: p.Name, Def: def}
				}
			}
		}
	}
}

func (l Layout) readPluginHooks(pc *PluginContents, p adapter.Plugin, link string, inline json.RawMessage) {
	var docs []json.RawMessage
	if data, err := os.ReadFile(filepath.Join(p.Root, "hooks", "hooks.json")); err == nil {
		docs = append(docs, data)
	}
	if len(inline) > 0 && inline[0] == '{' {
		docs = append(docs, inline)
	} else {
		for _, rel := range rawPaths(inline) {
			if rel, ok := pluginRel(rel); ok && rel != filepath.Join("hooks", "hooks.json") {
				if data, err := os.ReadFile(filepath.Join(p.Root, rel)); err == nil {
					docs = append(docs, data)
				}
			}
		}
	}
	for _, data := range docs {
		var doc struct {
			Hooks map[string][]struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
					Timeout any    `json:"timeout"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		if json.Unmarshal(data, &doc) != nil {
			pc.Notes = append(pc.Notes, fmt.Sprintf("%-12s plugin %s: unreadable hooks config", "store", p.Name))
			continue
		}
		events := make([]string, 0, len(doc.Hooks))
		for ev := range doc.Hooks {
			events = append(events, ev)
		}
		sort.Strings(events)
		for _, ev := range events {
			for _, group := range doc.Hooks[ev] {
				for _, h := range group.Hooks {
					if h.Type != "command" || h.Command == "" {
						continue
					}
					cmd := strings.ReplaceAll(h.Command, "${CLAUDE_PLUGIN_ROOT}", link)
					pc.Hooks = append(pc.Hooks, pluginHook{
						Plugin: p.Name, Event: ev, Matcher: group.Matcher, Timeout: h.Timeout,
						// The plugin's scripts read the variable themselves to
						// find their files and to pick Claude's reply shape.
						Command: "CLAUDE_PLUGIN_ROOT=" + shellQuote(link) + " " + cmd,
					})
				}
			}
		}
	}
}

// pluginReadContent reads a plugin item with ${CLAUDE_PLUGIN_ROOT} resolved
// to the plugin's stable link.
func (l Layout) pluginReadContent(it pluginItem, root string) (string, error) {
	path := it.Path
	if root != "" {
		if rel, err := filepath.Rel(l.PluginLink(it.Plugin), it.Path); err == nil {
			path = filepath.Join(root, rel)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(data), "${CLAUDE_PLUGIN_ROOT}", l.PluginLink(it.Plugin)), nil
}

// LinkedPlugins lists the plugins the last sync linked into the store, each
// with the install directory its link points at.
func (l Layout) LinkedPlugins() ([]adapter.Plugin, error) {
	entries, err := os.ReadDir(l.PluginsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []adapter.Plugin
	for _, e := range entries {
		if target, err := os.Readlink(l.PluginLink(e.Name())); err == nil {
			out = append(out, adapter.Plugin{Name: e.Name(), Root: target})
		}
	}
	return out, nil
}

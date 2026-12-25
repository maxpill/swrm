// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Manifest holds what's active and where. Disabled entries are "name"
// (all CLIs) or "cli:name" (one CLI).
type Manifest struct {
	Version int            `toml:"version"`
	Skills  SectionToggles `toml:"skills"`
	MCP     SectionToggles `toml:"mcp"`
	// Commands, Agents and Plugins share the name / "cli:name" grammar.
	// Plugins switches a whole plugin off.
	Commands SectionToggles `toml:"commands"`
	Agents   SectionToggles `toml:"agents"`
	Plugins  SectionToggles `toml:"plugins"`
	Sync     SyncSettings   `toml:"sync"`
	Rules    RulesSettings  `toml:"rules"`

	// Exists is true when the file was read from disk; a first run has none.
	Exists bool `toml:"-"`
}

// SyncSettings controls the sync that runs on its own.
type SyncSettings struct {
	// Auto runs a sync in the background when swrm starts. Pointer so an
	// absent key means "on once a real sync has run" while an explicit value wins.
	Auto *bool `toml:"auto"`
	// OneWay restores store→CLI-only sync: nothing added, edited or deleted
	// inside a CLI reaches the store unless adopted explicitly.
	OneWay bool `toml:"one_way"`
	// Adopt pulls CLI-local skills and MCP servers into the store on a
	// one-way sync. Two-way sync always does.
	Adopt bool `toml:"adopt"`
}

func (s SyncSettings) AutoEnabled() bool { return s.Auto == nil || *s.Auto }

// AutoSync reports whether swrm may sync at launch: an explicit `auto` wins,
// else only once a real sync has run. A manifest alone is not opting in: a
// Manage toggle saves one on a store that never synced.
func (l Layout) AutoSync(m *Manifest) bool {
	if m.Sync.Auto != nil {
		return *m.Sync.Auto
	}
	return l.Synced()
}

// Synced reports whether a real sync has run: only one writes the materialize lock.
func (l Layout) Synced() bool {
	_, err := os.Stat(l.LockPath())
	return err == nil
}

// RulesSettings names the CLI whose instructions file is the source of the
// canonical rules. Prose is never merged across CLIs; one file wins and is
// pushed to the rest.
type RulesSettings struct {
	Primary string `toml:"primary"`
}

// DefaultRulesPrimary is Claude Code: its CLAUDE.md is the file people
// actually maintain, and the other CLIs' AGENTS.md are commonly symlinks to
// it already.
const DefaultRulesPrimary = "claude"

func (r RulesSettings) PrimaryCLI() string {
	if r.Primary == "" {
		return DefaultRulesPrimary
	}
	return r.Primary
}

// Validate rejects a primary no registered CLI has: with none matching, no
// file is skipped and the rules would be pushed into the real primary too.
func (r RulesSettings) Validate(ids []string) error {
	if r.Primary == "" || slices.Contains(ids, r.Primary) {
		return nil
	}
	return fmt.Errorf("[rules] primary %q is not a CLI swrm knows (%s) — rules not synced", r.Primary, strings.Join(ids, ", "))
}

type SectionToggles struct {
	Disabled []string `toml:"disabled"`
}

func (s SectionToggles) Enabled(cliID, name string) bool {
	return !slices.Contains(s.Disabled, name) &&
		!slices.Contains(s.Disabled, cliID+":"+name)
}

// forget drops every toggle for name, whichever CLI it is for.
func (s *SectionToggles) forget(name string) bool {
	before := len(s.Disabled)
	s.Disabled = slices.DeleteFunc(s.Disabled, func(d string) bool {
		_, after, ok := strings.Cut(d, ":")
		return d == name || (ok && after == name)
	})
	return len(s.Disabled) != before
}

func (m *Manifest) section(kind string) *SectionToggles {
	switch kind {
	case "skill":
		return &m.Skills
	case "command":
		return &m.Commands
	case "agent":
		return &m.Agents
	}
	return &m.MCP
}

// forgetToggles drops the toggles of items that just left the store, or an item
// created later under the name would be off where nobody turned it off. A
// plugin's item of the same name is still switched by them, so they stay.
func (l Layout) forgetToggles(kind string, names ...string) error {
	m, err := LoadManifest(l.ManifestPath())
	if err != nil || !m.Exists || len(m.section(kind).Disabled) == 0 {
		return err
	}
	plugins, err := l.LinkedPlugins()
	if err != nil {
		return err
	}
	pc := l.readPluginContents(plugins)
	items := map[string][]pluginItem{"skill": pc.Skills, "command": pc.Commands, "agent": pc.Agents}[kind]
	changed := false
	for _, name := range names {
		_, server := pc.MCP[name]
		if (kind == "mcp" && server) || slices.ContainsFunc(items, func(it pluginItem) bool { return it.Name == name }) {
			continue
		}
		changed = m.section(kind).forget(name) || changed
	}
	if !changed {
		return nil
	}
	return m.Save(l.ManifestPath())
}

func LoadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Manifest{Version: 1}, nil
		}
		return nil, err
	}
	m, err := ParseManifest(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m.Exists = true
	return m, nil
}

// ParseManifest refuses an unknown key: a misspelled one_way loads as two-way sync.
func ParseManifest(data []byte) (*Manifest, error) {
	m := &Manifest{Version: 1}
	md, err := toml.Decode(string(data), m)
	if err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown key %s", strings.Join(keys, ", "))
	}
	return m, nil
}

func (m *Manifest) Save(path string) error {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(m); err != nil {
		return err
	}
	return writeFileAtomic(path, []byte(b.String()), 0o644)
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// MCPDef is one canonical MCP server definition. Env holds variable NAMES
// only — values are read from the shell environment at sync time and are
// never persisted in the store.
type MCPDef struct {
	Command string   `toml:"command,omitempty" json:"command,omitempty"`
	Args    []string `toml:"args,omitempty" json:"args,omitempty"`
	URL     string   `toml:"url,omitempty" json:"url,omitempty"`
	Env     []string `toml:"env,omitempty" json:"env,omitempty"`
}

type MCPDefs struct {
	Servers map[string]MCPDef `toml:"servers"`
}

func (l Layout) LoadMCPDefs() (*MCPDefs, error) {
	defs := &MCPDefs{Servers: map[string]MCPDef{}}
	data, err := os.ReadFile(l.MCPFile())
	if err != nil {
		if os.IsNotExist(err) {
			return defs, nil
		}
		return nil, err
	}
	if defs, err = ParseMCPDefs(data); err != nil {
		return nil, fmt.Errorf("parse %s: %w", l.MCPFile(), err)
	}
	return defs, nil
}

// ParseMCPDefs reads servers.toml; an unknown key is an error, because the next save would drop it.
func ParseMCPDefs(data []byte) (*MCPDefs, error) {
	defs := &MCPDefs{Servers: map[string]MCPDef{}}
	md, err := toml.Decode(string(data), defs)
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
	return defs, nil
}

func (d *MCPDefs) Save(l Layout) error {
	data, err := d.encode()
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(l.MCPFile()); err == nil {
		if string(old) == data {
			return nil
		}
		if _, err := backup(l.BackupsDir(), l.MCPFile()); err != nil {
			return err
		}
	}
	return writeFileAtomic(l.MCPFile(), []byte(data), 0o600)
}

func (d *MCPDefs) encode() (string, error) {
	var b strings.Builder
	err := toml.NewEncoder(&b).Encode(d)
	return b.String(), err
}

func (d *MCPDefs) names() []string {
	names := make([]string, 0, len(d.Servers))
	for n := range d.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// SyncMCP materializes canonical MCP defs into one CLI's config. JSON
// targets get swrm-owned entries under ServersKey (marked _swrm_managed);
// Codex's TOML gets a marker-delimited managed section so hand-written
// content and comments survive byte-for-byte.
func (l Layout) SyncMCP(cliID string, t adapter.ConfigTargets, m *Manifest, dryRun bool, reconcile ...bool) (payload string, changed bool, diff string, err error) {
	if t.MCP.Path == "" {
		return "", false, "", nil
	}
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return "", false, "", err
	}
	// It has no lock at hand, so every server in a Codex block counts as swrm's.
	base := map[string]LockItem{}
	owned, _, _, _ := l.managedMCP(t.MCP)
	for name := range owned {
		base[name] = LockItem{}
	}
	return l.syncMCP(cliID, t, m, defs, base, dryRun, len(reconcile) > 0 && reconcile[0])
}

// syncMCP is SyncMCP against a given set of defs, so a dry run can show the
// result of pulling CLI-side changes it has not written to the store.
func (l Layout) syncMCP(cliID string, t adapter.ConfigTargets, m *Manifest, defs *MCPDefs, base map[string]LockItem, dryRun, doReconcile bool) (payload string, changed bool, diff string, err error) {
	if t.MCP.Path == "" {
		return "", false, "", nil
	}
	// No early return on an empty set: an empty canonical set materializes as an empty managed region,
	// so removing the last server also clears its swrm-owned entries in every CLI.
	enabled := map[string]MCPDef{}
	for _, name := range defs.names() {
		if m.MCP.Enabled(cliID, name) {
			enabled[name] = defs.Servers[name]
		}
	}

	switch t.MCP.Format {
	case adapter.MCPTOMLTable:
		return l.syncMCPCodexTOML(t.MCP, enabled, knownServer(defs, base), dryRun, doReconcile)
	case adapter.MCPClaudeCodeJSON, adapter.MCPJSONServers, adapter.MCPOpenCodeJSON:
		return l.syncMCPJSON(t.MCP, enabled, base, dryRun, jsonEntryFor(t.MCP.Format), doReconcile)
	default:
		return "", false, "", fmt.Errorf("unknown MCP format %d", t.MCP.Format)
	}
}

// HandEditedMCP names the swrm-owned entries in a CLI's config that carry
// settings swrm cannot write back. It is read-only.
func (l Layout) HandEditedMCP(spec adapter.MCPConfigSpec) []string {
	if spec.Path == "" {
		return nil
	}
	data, err := os.ReadFile(spec.Path)
	if err != nil {
		return nil
	}
	var names []string
	switch spec.Format {
	case adapter.MCPJSONServers, adapter.MCPClaudeCodeJSON, adapter.MCPOpenCodeJSON:
		var doc map[string]any
		if readJSON(data, &doc) != nil {
			return nil
		}
		servers, _ := doc[spec.ServersKey].(map[string]any)
		for name, v := range servers {
			if e, _ := v.(map[string]any); e != nil && e["_swrm_managed"] == true && jsonHandEdited(e, jsonEntryFor(spec.Format)) {
				names = append(names, name)
			}
		}
	case adapter.MCPTOMLTable:
		_, content, err := l.codexConfig(spec)
		if err != nil {
			return nil
		}
		if block, ok := ExtractBlock(content, TOMLMarkers); ok {
			for name := range tomlHandEditedBlocks(block, spec.ServersKey) {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// knownServer reports whether swrm wrote, or would write, a server in its Codex block.
func knownServer(defs *MCPDefs, base map[string]LockItem) func(string) bool {
	return func(name string) bool {
		_, inStore := defs.Servers[name]
		_, inBase := base[name]
		return inStore || inBase
	}
}

func sameDef(a, b MCPDef) bool {
	if a.URL != b.URL || a.Command != b.Command || !slices.Equal(a.Args, b.Args) {
		return false
	}
	ae, be := slices.Clone(a.Env), slices.Clone(b.Env)
	slices.Sort(ae)
	slices.Sort(be)
	return slices.Equal(ae, be)
}

// ForeignMCPNames returns the server names a CLI's config defines that swrm did
// not write.
//
// Materializing lets a hand-written entry win over a canonical one of the same
// name, so a working config is never overwritten — but silently losing to a name
// clash is confusing, and this is what lets doctor say it happened.
func (l Layout) ForeignMCPNames(spec adapter.MCPConfigSpec) (map[string]bool, error) {
	out := map[string]bool{}
	if spec.Path == "" {
		return out, nil
	}
	switch spec.Format {
	case adapter.MCPJSONServers, adapter.MCPClaudeCodeJSON, adapter.MCPOpenCodeJSON:
		data, err := os.ReadFile(spec.Path)
		if err != nil {
			if os.IsNotExist(err) {
				return out, nil
			}
			return nil, err
		}
		var doc map[string]any
		if err := readJSON(data, &doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", spec.Path, err)
		}
		servers, _ := doc[spec.ServersKey].(map[string]any)
		for name, v := range servers {
			entry, _ := v.(map[string]any)
			if entry == nil || entry["_swrm_managed"] != true {
				out[name] = true
			}
		}
	case adapter.MCPTOMLTable:
		// Codex's swrm-owned tables live inside a marker-delimited section, so
		// anything defined outside it is the user's own.
		_, content, err := l.codexConfig(spec)
		if err != nil {
			if os.IsNotExist(err) {
				return out, nil
			}
			return nil, err
		}
		if out, err = foreignTOMLNames(stripBlock(content, TOMLMarkers), spec.ServersKey); err != nil {
			return nil, fmt.Errorf("parse %s: %w", spec.Path, err)
		}
	}
	return out, nil
}

// CurrentMCPPayload returns the serialized swrm-owned MCP payload currently in path, or "".
func CurrentMCPPayload(spec adapter.MCPConfigSpec) string {
	if spec.Path == "" {
		return ""
	}
	data, err := os.ReadFile(spec.Path)
	if err != nil {
		return ""
	}
	switch spec.Format {
	case adapter.MCPJSONServers, adapter.MCPClaudeCodeJSON, adapter.MCPOpenCodeJSON:
		var doc map[string]any
		if err := readJSON(data, &doc); err != nil {
			return ""
		}
		servers, _ := doc[spec.ServersKey].(map[string]any)
		b, _ := json.Marshal(mapValue(servers, true))
		return string(b)
	case adapter.MCPTOMLTable:
		payload, ok := ExtractBlock(string(data), TOMLMarkers)
		if !ok {
			return ""
		}
		return payload
	}
	return ""
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// tomlHandEditedBlocks returns, for each server table in the managed block
// that holds a key swrm does not generate, the raw text of that table and its
// sub-tables.
func tomlHandEditedBlocks(block, section string) map[string]string {
	var doc map[string]any
	if toml.Unmarshal([]byte(block), &doc) != nil {
		return nil
	}
	tables, _ := doc[section].(map[string]any)
	edited := map[string]bool{}
	for name, v := range tables {
		table, _ := v.(map[string]any)
		for k := range table {
			switch k {
			case "command", "args", "url", "env_vars", "bearer_token_env_var":
			default:
				edited[name] = true
			}
		}
	}
	if len(edited) == 0 {
		return nil
	}
	raw := map[string]*strings.Builder{}
	var cur *strings.Builder
	for _, line := range strings.Split(block, "\n") {
		if key, ok := tomlHeaderKey(line); ok {
			cur = nil
			if len(key) >= 2 && key[0] == section && edited[key[1]] {
				if raw[key[1]] == nil {
					raw[key[1]] = &strings.Builder{}
				}
				cur = raw[key[1]]
			}
		}
		if cur != nil {
			cur.WriteString(line + "\n")
		}
	}
	out := map[string]string{}
	for name, b := range raw {
		out[name] = strings.TrimRight(b.String(), "\n")
	}
	return out
}

// tomlStrayTables returns, verbatim, every table in the managed block outside
// section: Codex appends its own tables (hook trust) after the last one, which
// is inside the block when the block ends the file.
func tomlStrayTables(block, section string) []string {
	var out []string
	var cur *strings.Builder
	flush := func() {
		if cur != nil {
			out = append(out, strings.TrimRight(cur.String(), "\n"))
		}
		cur = nil
	}
	for _, line := range strings.Split(block, "\n") {
		if key, ok := tomlHeaderKey(line); ok {
			flush()
			if len(key) == 0 || key[0] != section {
				cur = &strings.Builder{}
			}
		}
		if cur != nil {
			cur.WriteString(line + "\n")
		}
	}
	flush()
	return out
}

// tomlUnknownTables returns the block's servers neither store nor baseline knows (`codex mcp add` puts them there).
func tomlUnknownTables(block, section string, known func(string) bool) string {
	kept := tomlHandEditedBlocks(block, section)
	_, taken := splitTOMLTables(block, section, func(name string) bool {
		_, edited := kept[name]
		return !edited && !known(name)
	})
	return taken
}

// strayManagedTables names the tables a sync moves out of a Codex managed
// block (see tomlStrayTables and tomlUnknownTables). It is read-only.
func (l Layout) strayManagedTables(spec adapter.MCPConfigSpec, known func(string) bool) []string {
	if spec.Format != adapter.MCPTOMLTable || spec.Path == "" {
		return nil
	}
	_, content, err := l.codexConfig(spec)
	if err != nil {
		return nil
	}
	block, ok := ExtractBlock(content, TOMLMarkers)
	if !ok {
		return nil
	}
	var out []string
	for _, table := range tomlStrayTables(block, spec.ServersKey) {
		header, _, _ := strings.Cut(table, "\n")
		out = append(out, strings.TrimSpace(header))
	}
	return append(out, tomlHeaders(tomlUnknownTables(block, spec.ServersKey, known))...)
}

func tomlHeaders(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if key, ok := tomlHeaderKey(line); ok && len(key) > 0 {
			out = append(out, "["+strings.Join(key, ".")+"]")
		}
	}
	return out
}

// orphanedSubTables names the user's sub-tables of servers leaving the block; Codex won't start on one alone.
func (l Layout) orphanedSubTables(cliID string, spec adapter.MCPConfigSpec, m *Manifest, defs *MCPDefs, known func(string) bool) []string {
	if spec.Format != adapter.MCPTOMLTable || spec.Path == "" {
		return nil
	}
	_, content, err := l.codexConfig(spec)
	if err != nil {
		return nil
	}
	block, _ := ExtractBlock(content, TOMLMarkers)
	outside := stripBlock(content, TOMLMarkers)
	foreign, err := foreignTOMLNames(outside, spec.ServersKey)
	if err != nil {
		return nil
	}
	kept := tomlHandEditedBlocks(block, spec.ServersKey)
	held, _ := tomlTableKeys(block, spec.ServersKey)
	_, taken := splitTOMLTables(outside, spec.ServersKey, func(name string) bool {
		_, inStore := defs.Servers[name]
		_, edited := kept[name]
		return held[name] && known(name) && !foreign[name] && !edited && (!inStore || !m.MCP.Enabled(cliID, name))
	})
	return tomlHeaders(taken)
}

// afterBlock puts tables right after the managed block's end marker.
func afterBlock(content string, tables []string) string {
	if len(tables) == 0 {
		return content
	}
	ei, _ := findMarker(content, TOMLMarkers.End)
	end := ei + len(TOMLMarkers.End)
	return content[:end] + "\n\n" + strings.Join(tables, "\n\n") + content[end:]
}

// syncMCPCodexTOML writes [mcp_servers.*] tables inside a marker-delimited
// managed section. Codex forwards env vars by NAME via env_vars — no
// secret values ever land in the file.
func (l Layout) syncMCPCodexTOML(spec adapter.MCPConfigSpec, enabled map[string]MCPDef, known func(string) bool, dryRun bool, reconcile ...bool) (payload string, changed bool, diff string, err error) {
	err = retryVendor(func() error {
		payload, changed, diff, err = l.syncMCPCodexTOMLOnce(spec, enabled, known, dryRun, reconcile...)
		return err
	})
	return payload, changed, diff, err
}

func (l Layout) syncMCPCodexTOMLOnce(spec adapter.MCPConfigSpec, enabled map[string]MCPDef, known func(string) bool, dryRun bool, reconcile ...bool) (string, bool, string, error) {
	doReconcile := len(reconcile) > 0 && reconcile[0]
	raw, existing, err := l.codexConfig(spec)
	if err != nil && !os.IsNotExist(err) {
		return "", false, "", err
	}

	foreignServers, _ := l.foreignTOMLServers(spec)
	var kept map[string]string
	var stray []string
	var held map[string]bool // the servers in the block swrm answers for
	if block, ok := ExtractBlock(existing, TOMLMarkers); ok {
		kept = tomlHandEditedBlocks(block, spec.ServersKey)
		stray = tomlStrayTables(block, spec.ServersKey)
		if unknown := tomlUnknownTables(block, spec.ServersKey, known); unknown != "" {
			stray = append(stray, unknown)
		}
		held, _ = tomlTableKeys(block, spec.ServersKey)
		maps.DeleteFunc(held, func(name string, _ bool) bool { return !known(name) })
	}
	outsideBlock := stripBlock(existing, TOMLMarkers)
	foreign, err := foreignTOMLNames(outsideBlock, spec.ServersKey)
	if err != nil {
		return "", false, "", fmt.Errorf("parse %s: %w", spec.Path, err)
	}
	names := make([]string, 0, len(enabled))
	cleanedOutside := outsideBlock
	for n, def := range enabled {
		if foreign[n] {
			if doReconcile || (foreignTOMLPlain(outsideBlock, spec.ServersKey, n) && sameDef(foreignServers[n], def)) {
				// An inline-table or dotted-key server has no [header] to remove; it stays foreign.
				if removed := removeTOMLTable(cleanedOutside, spec.ServersKey, n); removed != cleanedOutside {
					cleanedOutside = removed
					names = append(names, n)
				}
			}
			continue
		}
		names = append(names, n)
	}
	for n := range kept {
		if _, on := enabled[n]; !on && !foreign[n] {
			names = append(names, n) // hand-edited: the user's, even once the store drops it
		}
	}
	sort.Strings(names)
	for n := range held {
		if !foreign[n] && !slices.Contains(names, n) {
			cleanedOutside = removeTOMLTable(cleanedOutside, spec.ServersKey, n) // see orphanedSubTables
		}
	}

	var b strings.Builder
	for _, name := range names {
		def := enabled[name]
		if raw, ok := kept[name]; ok {
			b.WriteString(raw + "\n\n")
			continue
		}
		fmt.Fprintf(&b, "[%s.%s]\n", spec.ServersKey, tomlString(name))
		if def.Command != "" {
			fmt.Fprintf(&b, "command = %s\n", tomlString(def.Command))
		}
		if len(def.Args) > 0 {
			fmt.Fprintf(&b, "args = %s\n", tomlStringArray(def.Args))
		}
		if def.URL != "" {
			fmt.Fprintf(&b, "url = %s\n", tomlString(def.URL))
			if len(def.Env) > 0 {
				fmt.Fprintf(&b, "bearer_token_env_var = %s\n", tomlString(def.Env[0]))
			}
		} else if len(def.Env) > 0 {
			fmt.Fprintf(&b, "env_vars = %s\n", tomlStringArray(def.Env))
		}
		b.WriteString("\n")
	}
	payload := strings.TrimRight(b.String(), "\n")

	var updated string
	var changed bool
	if cleanedOutside != outsideBlock {
		updated, _, err = UpsertBlock(cleanedOutside, payload, TOMLMarkers)
		if err != nil {
			return "", false, "", err
		}
		updated = afterBlock(updated, stray)
		changed = raw != updated
		// Never hand Codex a config it cannot parse: if taking over a table
		// left a duplicate or broke the document, the file is not written.
		var probe map[string]any
		if err := toml.Unmarshal([]byte(updated), &probe); err != nil {
			return "", false, "", fmt.Errorf("%s: taking over hand-written MCP tables would produce invalid TOML (%v); left unchanged", spec.Path, err)
		}
	} else {
		if _, has := ExtractBlock(existing, TOMLMarkers); !has && payload == "" {
			return payload, false, "", nil
		}
		updated, _, err = UpsertBlock(existing, payload, TOMLMarkers)
		if err != nil {
			return "", false, "", err
		}
		updated = afterBlock(updated, stray)
		changed = raw != updated
		var probe map[string]any
		if changed {
			if err := toml.Unmarshal([]byte(updated), &probe); err != nil {
				return "", false, "", fmt.Errorf("%s: the managed MCP block would produce invalid TOML (%v); left unchanged", spec.Path, err)
			}
		}
	}
	if !changed {
		return payload, false, "", nil
	}
	if dryRun {
		return payload, true, mcpDiff(spec.Path, raw, updated), nil
	}
	if raw != "" {
		if _, err := backup(l.BackupsDir(), spec.Path); err != nil {
			return "", false, "", err
		}
	}
	return payload, true, "", writeVendorFile(spec.Path, raw, []byte(updated), 0o644)
}

func removeTOMLTable(content, section, name string) string {
	rest, _ := splitTOMLTables(content, section, func(n string) bool { return n == name })
	return rest
}

// splitTOMLTables cuts the tables of section that take picks out of content,
// verbatim. Comments after a cut table stay in rest: they belong to what
// follows it.
func splitTOMLTables(content, section string, take func(name string) bool) (rest, taken string) {
	var out, cut, held []string
	current, inTarget := "", false
	for _, line := range strings.Split(content, "\n") {
		if key, ok := tomlHeaderKey(line); ok {
			target := len(key) >= 2 && key[0] == section && take(key[1])
			if target && (key[1] == current || strings.TrimSpace(strings.Join(held, "")) == "") {
				cut = append(cut, held...)
			} else {
				out = append(out, held...)
			}
			held, current, inTarget = nil, "", target
			if target {
				current = key[1]
				cut = append(cut, line)
				continue
			}
		}
		if !inTarget {
			out = append(out, line)
			continue
		}
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			held = append(held, line)
			continue
		}
		cut = append(append(cut, held...), line)
		held = nil
	}
	return strings.Join(append(out, held...), "\n"), strings.Trim(strings.Join(cut, "\n"), "\n")
}

// codexConfig reads a Codex config as it is (raw) and with a managed block
// that lost one marker rebuilt from the file's own baseline (content).
func (l Layout) codexConfig(spec adapter.MCPConfigSpec) (raw, content string, err error) {
	data, err := os.ReadFile(spec.Path)
	if err != nil {
		return "", "", err
	}
	raw = string(data)
	if !BrokenBlock(raw, TOMLMarkers) {
		return raw, raw, nil
	}
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		return "", "", err
	}
	return raw, repairTOMLBlock(raw, spec.ServersKey, lock.mcpBaseline(spec.Path)), nil
}

// repairTOMLBlock rebuilds a managed block that has one marker left: Codex
// deletes the comment above a table it edits. The tables in base are swrm's,
// every other one the user's. Anything it cannot rebuild without changing what
// the file says comes back as it was.
func repairTOMLBlock(content, section string, base map[string]LockItem) string {
	if strings.Count(content, TOMLMarkers.Start)+strings.Count(content, TOMLMarkers.End) != 1 {
		return content
	}
	rest, taken := splitTOMLTables(content, section, func(name string) bool {
		_, ok := base[name]
		return ok
	})
	lines := strings.Split(rest, "\n")
	at := slices.IndexFunc(lines, func(line string) bool {
		t := strings.TrimSpace(line)
		return t == TOMLMarkers.Start || t == TOMLMarkers.End
	})
	if at < 0 {
		return content
	}
	lines[at] = TOMLMarkers.Start + "\n" + taken + "\n" + TOMLMarkers.End
	repaired := strings.Join(lines, "\n")
	var before, after map[string]any
	if toml.Unmarshal([]byte(content), &before) != nil || toml.Unmarshal([]byte(repaired), &after) != nil || !reflect.DeepEqual(before, after) {
		return content
	}
	return repaired
}

// tomlHeaderKey parses a [table] header line into its dotted key parts,
// unquoting each and ignoring whitespace and a trailing comment. Array-of-
// tables headers ([[x]]) are reported as headers with no key, so they still
// end the table being skipped.
func tomlHeaderKey(line string) ([]string, bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	if strings.HasPrefix(s, "[[") {
		return nil, true
	}
	var parts []string
	var cur strings.Builder
	i := 1
	for i < len(s) {
		c := s[i]
		switch c {
		case '"', '\'':
			end := strings.IndexByte(s[i+1:], c)
			if end < 0 {
				return nil, false
			}
			cur.WriteString(s[i+1 : i+1+end])
			i += end + 2
			continue
		case '.':
			parts = append(parts, cur.String())
			cur.Reset()
		case ']':
			parts = append(parts, cur.String())
			rest := strings.TrimSpace(s[i+1:])
			if rest != "" && !strings.HasPrefix(rest, "#") {
				return nil, false
			}
			return parts, true
		case ' ', '\t':
		default:
			cur.WriteByte(c)
		}
		i++
	}
	return nil, false
}

// foreignTOMLPlain reports whether a hand-written server table uses only the
// keys swrm itself writes, so replacing it with the managed one loses nothing.
func foreignTOMLPlain(content, section, name string) bool {
	var doc map[string]any
	if toml.Unmarshal([]byte(content), &doc) != nil {
		return false
	}
	servers, _ := doc[section].(map[string]any)
	table, _ := servers[name].(map[string]any)
	for k := range table {
		switch k {
		case "command", "args", "url", "env_vars", "bearer_token_env_var":
		default:
			return false
		}
	}
	return table != nil
}

// tomlString is a TOML basic string. Go's %q emits \x, \a and \v, none of
// which a TOML 1.0 parser accepts.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlStringArray(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = tomlString(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// stripBlock removes the managed region (markers included) from content.
func stripBlock(content string, m Markers) string {
	si, _ := findMarker(content, m.Start)
	ei, _ := findMarker(content, m.End)
	if si == -1 || ei == -1 || ei < si {
		return content
	}
	return content[:si] + content[ei+len(m.End):]
}

// tomlTableKeys returns the sub-table names under key in a TOML document.
func tomlTableKeys(content, key string) (map[string]bool, error) {
	doc := map[string]any{}
	if err := toml.Unmarshal([]byte(content), &doc); err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	if table, ok := doc[key].(map[string]any); ok {
		for name := range table {
			keys[name] = true
		}
	}
	return keys, nil
}

// foreignTOMLNames is the servers content defines itself, not ones it only adds sub-tables to.
func foreignTOMLNames(content, section string) (map[string]bool, error) {
	names, err := tomlTableKeys(content, section)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		if key, ok := tomlHeaderKey(line); ok && len(key) == 2 && key[0] == section {
			own[key[1]] = true
		}
	}
	rest, _ := splitTOMLTables(content, section, func(name string) bool { return !own[name] })
	if left, err := tomlTableKeys(rest, section); err == nil {
		for name := range names {
			if !left[name] {
				delete(names, name)
			}
		}
	}
	return names, nil
}

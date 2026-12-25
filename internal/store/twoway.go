// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// managedMCP reads the servers swrm owns in one CLI's config, plus the names
// of everything else there; handEdited are the foreign ones that still carry
// swrm's mark but hold settings it cannot model. ok is false when the file cannot be read or
// parsed: that is "unknown", never "every server was deleted".
func (l Layout) managedMCP(spec adapter.MCPConfigSpec) (owned map[string]MCPDef, foreign, handEdited map[string]bool, ok bool) {
	if spec.Path == "" {
		return nil, nil, nil, false
	}
	data, err := os.ReadFile(spec.Path)
	if err != nil {
		return nil, nil, nil, false
	}
	owned, foreign, handEdited = map[string]MCPDef{}, map[string]bool{}, map[string]bool{}
	switch spec.Format {
	case adapter.MCPJSONServers, adapter.MCPClaudeCodeJSON, adapter.MCPOpenCodeJSON:
		var doc map[string]any
		if readJSON(data, &doc) != nil {
			return nil, nil, nil, false
		}
		servers, isMap := doc[spec.ServersKey].(map[string]any)
		if !isMap && doc[spec.ServersKey] != nil {
			return nil, nil, nil, false
		}
		for name, v := range servers {
			entry, _ := v.(map[string]any)
			switch {
			case entry == nil || entry["_swrm_managed"] != true:
				foreign[name] = true
			case jsonHandEdited(entry, jsonEntryFor(spec.Format)):
				foreign[name], handEdited[name] = true, true
			default:
				owned[name] = mcpDefFromJSON(entry)
			}
		}
	case adapter.MCPTOMLTable:
		_, content, err := l.codexConfig(spec)
		if err != nil || BrokenBlock(content, TOMLMarkers) {
			return nil, nil, nil, false
		}
		if foreign, err = foreignTOMLNames(stripBlock(content, TOMLMarkers), spec.ServersKey); err != nil {
			return nil, nil, nil, false
		}
		if block, has := ExtractBlock(content, TOMLMarkers); has {
			if owned, err = parseTOMLServers(block); err != nil {
				return nil, nil, nil, false
			}
			for name := range tomlHandEditedBlocks(block, spec.ServersKey) {
				delete(owned, name)
				foreign[name], handEdited[name] = true, true
			}
		}
	default:
		return nil, nil, nil, false
	}
	return owned, foreign, handEdited, true
}

// ownedSkills is the set of store links in one CLI's skills dir. ok is false
// when the dir cannot be read, for the same reason as managedMCP.
func (l Layout) ownedSkills(dir string) (map[string]bool, bool) {
	if dir == "" {
		return nil, false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	out := map[string]bool{}
	for _, e := range entries {
		if owned, _ := l.ownsLink(filepath.Join(dir, e.Name())); owned {
			out[e.Name()] = true
		}
	}
	return out, true
}

// renamedSkillLinks maps a store skill to the other name a link to it carries
// in dir: the user renamed the link, which says nothing about the skill.
func (l Layout) renamedSkillLinks(dir string) map[string]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, e := range entries {
		if owned, target := l.ownsLink(filepath.Join(dir, e.Name())); owned && filepath.Base(target) != e.Name() {
			out[filepath.Base(target)] = e.Name()
		}
	}
	return out
}

func defEqual(a, b MCPDef) bool {
	return a.Command == b.Command && a.URL == b.URL &&
		slices.Equal(a.Args, b.Args) && slices.Equal(a.Env, b.Env)
}

// mergeDef applies what changed in a CLI (seen → cur) on top of the store's
// definition. Only changed fields move, so a CLI that cannot show some of a
// definition — a literal-value target omits env names the shell lacks —
// never erases them from the store.
func mergeDef(seen, cur, store MCPDef) MCPDef {
	out := store
	out.Args = slices.Clone(store.Args)
	out.Env = slices.Clone(store.Env)
	if cur.Command != seen.Command {
		out.Command = cur.Command
	}
	if !slices.Equal(cur.Args, seen.Args) {
		out.Args = slices.Clone(cur.Args)
	}
	if cur.URL != seen.URL {
		out.URL = cur.URL
	}
	for _, name := range seen.Env {
		if !slices.Contains(cur.Env, name) {
			out.Env = slices.DeleteFunc(out.Env, func(e string) bool { return e == name })
		}
	}
	for _, name := range cur.Env {
		if !slices.Contains(seen.Env, name) && !slices.Contains(out.Env, name) {
			out.Env = append(out.Env, name)
		}
	}
	// A remote server's first env name is its bearer token.
	if out.URL != "" && len(cur.Env) > 0 && (len(seen.Env) == 0 || cur.Env[0] != seen.Env[0]) {
		bearer := cur.Env[0]
		out.Env = append([]string{bearer}, slices.DeleteFunc(out.Env, func(e string) bool { return e == bearer })...)
	}
	return out
}

// isReset tells a reinstalled or wiped CLI from deletions made in it: nothing
// swrm-owned is left at all, or every baselined item still in the store went
// at once. Propagating a reset would delete everywhere what one CLI lost. An
// item that is new since the baseline (a rename leaves the old name's
// replacement behind as a foreign entry) shows the file was edited, not wiped.
// So does an entry with swrm's mark under a new name (renamed), which a fresh
// config never holds.
func isReset(gone, live, ownedLeft, added, renamed int) bool {
	return gone > 0 && renamed == 0 && ((ownedLeft == 0 && added == 0) || (gone == live && live >= 2))
}

type mcpChange struct {
	cli     string
	def     MCPDef
	deleted bool
}

// pullBack is the backwards half of two-way sync: whatever was edited or
// deleted inside a CLI since the last sync is folded into defs and the
// returned skill list, so the forward pass carries it to every other CLI.
// Without a baseline (first run, older lock) nothing is detected. Changes
// are written to the store unless dryRun.
//
// MCP changes are saved before skills are removed so an MCP save failure
// never leaves store skills deleted while CLI links sit unsynced.
func (l Layout) pullBack(installed []adapter.Installed, m *Manifest, lock *Lock, defs *MCPDefs, skills []string, pullMCP, pullSkills, dryRun bool, rep *SyncReport) ([]string, error) {
	changes := map[string][]mcpChange{}
	// A store edit since the last sync beats a CLI edit of the same server.
	storeMoved := map[string]bool{}
	var deletedSkills []string
	skillFrom := map[string]string{}
	skillDirs := map[string]bool{}
	skillSharers := map[string][]string{}
	togglesMoved := false
	for _, in := range installed {
		dir := physicalDir(in.Adapter.ConfigTargets().SkillsDir)
		skillSharers[dir] = append(skillSharers[dir], in.Adapter.Info().ID)
	}
	// What a toggle switched off is swrm's own removal, never the user's.
	enabledIn := func(toggles SectionToggles, ids []string, name string) bool {
		return slices.ContainsFunc(ids, func(id string) bool { return toggles.Enabled(id, name) })
	}

	for _, in := range installed {
		id := in.Adapter.Info().ID
		label := targetLabel(in.Adapter)
		t := in.Adapter.ConfigTargets()

		if base := lock.Baseline(id, "mcp", t.MCP.Path); pullMCP && len(base) > 0 {
			if owned, foreign, handEdited, ok := l.managedMCP(t.MCP); ok {
				var dels []string
				live, added, renamed := 0, 0, 0
				for name := range foreign {
					if _, inBase := base[name]; !inBase {
						if _, inStore := defs.Servers[name]; inStore {
							added++
						}
					}
				}
				for name, it := range base {
					store, inStore := defs.Servers[name]
					if !inStore && it.Def == nil && it.Seen != nil && m.MCP.Enabled(id, name) {
						// A plugin's server has no store copy to carry the edit into.
						if cur, has := owned[name]; has && !defEqual(cur, *it.Seen) {
							rep.Notes = append(rep.Notes, fmt.Sprintf(
								"%-12s mcp         %-24s is a plugin's: the edit made in %s is overwritten with the plugin's version", "store", name, label))
						}
					}
					if !inStore || !m.MCP.Enabled(id, name) {
						continue // removed in the store or switched off here; the forward pass removes it
					}
					live++
					if it.Def != nil && !defEqual(*it.Def, store) && !handEdited[name] {
						storeMoved[name] = true
					}
					cur, has := owned[name]
					switch {
					case !has && !foreign[name]:
						dels = append(dels, name)
					case has && it.Seen != nil && !defEqual(cur, *it.Seen):
						merged := mergeDef(*it.Seen, cur, store)
						if merged.Command == "" && merged.URL == "" {
							rep.Notes = append(rep.Notes, fmt.Sprintf(
								"%-12s mcp         %-24s edited in %s to have no command or url — ignored", "store", name, label))
							continue
						}
						changes[name] = append(changes[name], mcpChange{cli: label, def: merged})
					}
				}
				// An owned entry swrm never wrote here and the store doesn't know is the user's rename or copy of one.
				// Removing it as a store deletion would lose the server everywhere.
				for name, def := range owned {
					_, inBase := base[name]
					_, inStore := defs.Servers[name]
					if inBase || inStore {
						continue
					}
					renamed++
					if err := ValidateMCPDef(name, def); err != nil {
						rep.Notes = append(rep.Notes, fmt.Sprintf(
							"%-12s mcp         %-24s added in %s is not shared, left as yours: %v", "store", name, label, err))
						rep.holdMCP(label, name, def)
						for _, old := range dels {
							if seen := base[old].Seen; seen != nil && defEqual(*seen, def) {
								rep.Notes = append(rep.Notes, fmt.Sprintf(
									"%-12s mcp         %-24s renamed to %q in %s — a rename is not a deletion; it is restored under its own name", "store", old, name, label))
								dels = slices.DeleteFunc(dels, func(n string) bool { return n == old })
								break
							}
						}
						continue
					}
					// A toggle for a server the store does not have is stale;
					// obeying it would delete the entry the user just renamed.
					if !m.MCP.Enabled(id, name) {
						togglesMoved = m.MCP.forget(name)
					}
					changes[name] = append(changes[name], mcpChange{cli: label, def: def})
				}
				if isReset(len(dels), live, len(owned)+len(handEdited), added, renamed) {
					rep.Notes = append(rep.Notes, fmt.Sprintf(
						"%-12s every swrm MCP server is gone from %s — treated as a reset, not %d deletion(s); they will be restored (`swrm mcp remove` deletes on purpose)", label, t.MCP.Path, len(dels)))
				} else {
					for _, name := range dels {
						changes[name] = append(changes[name], mcpChange{cli: label, deleted: true})
					}
				}
			}
		}

		skillDir := physicalDir(t.SkillsDir)
		if skillDirs[skillDir] {
			continue // a dir several CLIs share is judged once
		}
		skillDirs[skillDir] = true
		var base map[string]LockItem
		for _, other := range installed {
			ot := other.Adapter.ConfigTargets()
			if physicalDir(ot.SkillsDir) != skillDir {
				continue
			}
			for name, it := range lock.Baseline(other.Adapter.Info().ID, "skills", ot.SkillsDir) {
				if base == nil {
					base = map[string]LockItem{}
				}
				if _, has := base[name]; !has {
					base[name] = it
				}
			}
		}
		if pullSkills && len(base) > 0 {
			if owned, ok := l.ownedSkills(t.SkillsDir); ok {
				var gone []string
				live := 0
				renamed := l.renamedSkillLinks(t.SkillsDir)
				bundled := BuiltinSkills(t.BuiltinSkillsDir)
				for name, it := range base {
					if !slices.Contains(skills, name) {
						_, err := os.Lstat(filepath.Join(t.SkillsDir, name))
						if os.IsNotExist(err) && fileExists(l.CommandPath(name)) && fileExists(l.commandSkillDir(name)) && enabledIn(m.Commands, skillSharers[skillDir], name) {
							rep.Notes = append(rep.Notes, fmt.Sprintf(
								"%-12s skill       %-24s command's skill link deleted in %s — relinked; disable it under [commands] in the manifest to keep it out", "store", name, label))
						}
						continue
					}
					if !enabledIn(m.Skills, skillSharers[skillDir], name) {
						continue
					}
					live++
					if owned[name] {
						continue
					}
					if _, err := os.Lstat(filepath.Join(t.SkillsDir, name)); err == nil || bundled[name] {
						continue // replaced by the user's own entry or held for the CLI's built-in: not a deletion
					}
					if alias, ok := renamed[name]; ok {
						rep.Notes = append(rep.Notes, fmt.Sprintf(
							"%-12s skill       %-24s linked as %q in %s — a rename is not a deletion; the link is restored under its own name", "store", name, alias, id))
						continue
					}
					if it.Fingerprint != "" && !l.skillUnchanged(name, it.Fingerprint) {
						rep.Notes = append(rep.Notes, fmt.Sprintf(
							"%-12s skill       %-24s deleted in %s but edited in the store — kept the edit", "store", name, label))
						continue
					}
					gone = append(gone, name)
				}
				if isReset(len(gone), live, len(owned), 0, 0) {
					rep.Notes = append(rep.Notes, fmt.Sprintf(
						"%-12s every swrm skill link is gone from %s — treated as a reset, not %d deletion(s); they will be relinked (`swrm skill remove` deletes on purpose)", label, t.SkillsDir, len(gone)))
				} else {
					for _, name := range gone {
						if _, dup := skillFrom[name]; !dup {
							deletedSkills = append(deletedSkills, name)
							skillFrom[name] = label
						}
					}
				}
			}
		}
	}

	verb := func(s string) string {
		if dryRun {
			return "would be " + s
		}
		return s
	}
	if togglesMoved && !dryRun {
		if err := m.Save(l.ManifestPath()); err != nil {
			return skills, err
		}
	}
	before := defs.names()
	names := make([]string, 0, len(changes))
	for name := range changes {
		names = append(names, name)
	}
	sort.Strings(names)
	mcpDirty := false
	for _, name := range names {
		var edits, dels []mcpChange
		for _, c := range changes[name] {
			if c.deleted {
				dels = append(dels, c)
			} else if !defEqual(c.def, defs.Servers[name]) {
				edits = append(edits, c)
			}
		}
		clis := func(cs []mcpChange) string {
			var out []string
			for _, c := range cs {
				out = append(out, c.cli)
			}
			return strings.Join(out, ", ")
		}
		switch {
		case len(edits)+len(dels) == 0:
		case storeMoved[name]:
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s mcp         %-24s changed in the store and in %s — kept the store's version", "store", name, clis(append(edits, dels...))))
		case len(edits) > 1 && slices.ContainsFunc(edits[1:], func(c mcpChange) bool { return !defEqual(c.def, edits[0].def) }):
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s mcp         %-24s edited differently in %s — kept the store's version", "store", name, clis(edits)))
		case len(edits) > 0:
			action := "edited"
			if _, known := defs.Servers[name]; !known {
				action = "added"
			}
			defs.Servers[name] = edits[0].def
			mcpDirty = true
			rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s %-11s %-24s %s", "store", "mcp", name, verb(action)+" ← "+clis(edits)))
			if len(dels) > 0 {
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s mcp         %-24s deleted in %s but edited in %s — kept the edit", "store", name, clis(dels), clis(edits)))
			}
		default:
			if held := l.Holders("mcp", name, installed); len(held) > 0 {
				rep.Notes = append(rep.Notes, keptNote("mcp", name, clis(dels), held))
				continue
			}
			delete(defs.Servers, name)
			mcpDirty = true
			rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s %-11s %-24s %s", "store", "mcp", name, verb("removed")+" ← deleted in "+clis(dels)))
		}
	}

	if mcpDirty {
		if dryRun {
			old, _ := os.ReadFile(l.MCPFile())
			after, err := defs.encode()
			if err != nil {
				return skills, err
			}
			rep.addDiff("store", "mcp", mcpDiff(l.MCPFile(), string(old), after))
		} else {
			if err := l.forgetToggles("mcp", removedFrom(before, defs)...); err != nil {
				return skills, err
			}
			if err := defs.Save(l); err != nil {
				return skills, err
			}
		}
	}

	sort.Strings(deletedSkills)
	for _, name := range deletedSkills {
		if held := l.Holders("skill", name, installed); len(held) > 0 {
			rep.Notes = append(rep.Notes, keptNote("skill", name, skillFrom[name], held))
			continue
		}
		line := fmt.Sprintf("%-12s %-11s %-24s %s", "store", "skill", name, verb("removed")+" ← deleted in "+skillFrom[name])
		if !dryRun {
			dest, err := l.RemoveSkill(name)
			if err != nil {
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s skill       %-24s deleted in %s but could not be removed from the store: %v", "store", name, skillFrom[name], err))
				continue
			}
			line += " (backup " + dest + ")"
		}
		rep.Lines = append(rep.Lines, line)
		skills = slices.DeleteFunc(slices.Clone(skills), func(s string) bool { return s == name })
	}

	return skills, nil
}

// settleDefs moves every target's MCP baseline Def to the store pullBack just
// saved, keeping Seen, and reports whether anything moved. pullBack has judged
// each CLI against the old Defs; left in place, they would be judged again.
// A hand-edited entry was not judged, so its Def waits until it can be.
func (l Layout) settleDefs(lock *Lock, installed []adapter.Installed, defs *MCPDefs) bool {
	moved := false
	for _, in := range installed {
		spec := in.Adapter.ConfigTargets().MCP
		base := lock.Baseline(in.Adapter.Info().ID, "mcp", spec.Path)
		var handEdited map[string]bool
		for name, it := range base {
			if store, inStore := defs.Servers[name]; inStore && (it.Def == nil || !defEqual(*it.Def, store)) {
				if handEdited == nil {
					_, _, handEdited, _ = l.managedMCP(spec)
				}
				if handEdited[name] {
					continue
				}
				it.Def = &store
				base[name] = it
				moved = true
			}
		}
	}
	return moved
}

// recordBaseline reads back what one CLI holds after the forward pass, so the
// next sync can tell a change made there from one made in the store. Reading
// the written file with the same reader pullBack uses keeps the two in step.
//
// A CLI whose write failed (mcpFailed) still holds what it held, so its Seen
// stays; its Def moves to the store value it would have received. Left stale,
// that Def reads as a store edit since the last sync and makes the store win
// over edits made in every other CLI.
//
// Every entry swrm wrote is recorded, a plugin's (no Def) too: one missing
// from the baseline reads next time as the user's copy and is adopted. A
// hand-edited entry keeps the item from before the edit, so the edit or a
// deletion is seen once it can be pulled.
func (l Layout) recordBaseline(lock *Lock, id string, t adapter.ConfigTargets, defs *MCPDefs, mcpOK, mcpFailed, skillsOK bool) {
	if mcpFailed && t.MCP.Path != "" {
		items := map[string]LockItem{}
		_, _, handEdited, _ := l.managedMCP(t.MCP)
		for name, it := range lock.Baseline(id, "mcp", t.MCP.Path) {
			if store, inStore := defs.Servers[name]; inStore && !handEdited[name] {
				it.Def = &store
			}
			items[name] = it
		}
		lock.SetBaseline(id, "mcp", t.MCP.Path, items)
	}
	if mcpOK && t.MCP.Path != "" {
		items := map[string]LockItem{}
		if owned, _, handEdited, ok := l.managedMCP(t.MCP); ok {
			for name, seen := range owned {
				it := LockItem{Seen: &seen}
				if store, inStore := defs.Servers[name]; inStore {
					it.Def = &store
				} else if ValidateMCPDef(name, seen) != nil {
					continue // held as the user's, see pullBack
				}
				items[name] = it
			}
			prev := lock.Baseline(id, "mcp", t.MCP.Path)
			for name := range handEdited {
				_, inStore := defs.Servers[name]
				if it, has := prev[name]; has && (inStore || it.Def == nil) {
					items[name] = it
				}
			}
		}
		lock.SetBaseline(id, "mcp", t.MCP.Path, items)
	}
	if skillsOK && t.SkillsDir != "" {
		items := map[string]LockItem{}
		if owned, ok := l.ownedSkills(t.SkillsDir); ok {
			for name := range owned {
				items[name] = LockItem{Fingerprint: l.skillFingerprint(name)}
			}
		}
		lock.SetBaseline(id, "skills", t.SkillsDir, items)
	}
}

// keptNote says why a deletion did not reach the store.
func keptNote(kind, name, from string, held []string) string {
	return fmt.Sprintf("%-12s %-11s %-24s deleted in %s but %s still holds its own copy — kept in the store; the deletion holds once that copy is removed too",
		"store", kind, name, from, strings.Join(held, ", "))
}

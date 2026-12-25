// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/maxpill/swrm/internal/adapter"
)

// extras is what the forward pass materializes beyond the store's skills, MCP
// and rules: commands, agents, and everything enabled plugins ship.
type extras struct {
	pc            PluginContents
	pluginRoot    map[string]string
	pluginSkills  []pluginItem
	commands      []srcItem // store first, then plugins' not shadowed by one
	agents        []srcItem
	commandSkills []srcItem // commands as skills, for CLIs without command files
	storeCommands map[string]string
	storeAgents   map[string]string
	native        map[string]map[string]bool // target label → plugins it loads itself
	frozen        map[string]map[string]bool // "commands"/"agents" → store items that could not be read
	frozenSkills  map[string]error           // store skills that exist but could not be read
	nativeUnread  map[string]bool            // target label → its plugin list could not be read
	adoptedAway   map[string]bool            // dry run: files adoption would replace
	adoptedSkills map[string]Adoptable       // dry run: skills adoption would copy into the store
	hold          held                       // store sources that are gone: their kinds are left alone
	heldMCP       map[string]map[string]MCPDef
}

func itemMap(items []srcItem) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		if it.Plugin == "" {
			out[it.Name] = it.Content
		}
	}
	return out
}

func itemNames(items []srcItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Name)
	}
	return out
}

func (l Layout) storeItems(dir string, list func() ([]string, error), rep *SyncReport) ([]srcItem, map[string]bool, error) {
	names, err := list()
	if err != nil {
		return nil, nil, err
	}
	items, unreadable := l.loadItems(dir, names, rep)
	return items, unreadable, nil
}

// withFound adds what a dry run would have adopted, so it reports what the
// real run (which adopts first) will write.
func (l Layout) withFound(items []srcItem, found []Adoptable, kind string) []srcItem {
	for _, it := range found {
		if it.Kind != kind || slices.Contains(itemNames(items), it.Name) {
			continue
		}
		path := l.CommandPath(it.Name)
		if kind == "agent" {
			path = l.AgentPath(it.Name)
		}
		items = append(items, srcItem{Name: it.Name, Content: it.content, Source: path})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// pullBackAllItems carries into the store what was edited or deleted in a CLI
// since the last sync, returning the lists as they then are. An edit beats a
// deletion. adopted is what this sync took into the store.
func (l Layout) pullBackAllItems(installed []adapter.Installed, m *Manifest, lock *Lock, adopted []Adoptable, commands, agents []srcItem, pullCommands, pullAgents, dryRun bool, rep *SyncReport) ([]srcItem, []srcItem) {
	type gone struct{ kind, name, from string }
	var dels []gone
	seen := map[string]bool{}
	sharers := map[string][]string{}
	for _, in := range installed {
		t := in.Adapter.ConfigTargets()
		if f, ok := commandFormat(t.Commands); ok {
			sharers[itemsKey("commands", f.dir)] = append(sharers[itemsKey("commands", f.dir)], in.Adapter.Info().ID)
		}
		if f, ok := agentFormat(t.Agents); ok {
			sharers[itemsKey("agents", f.dir)] = append(sharers[itemsKey("agents", f.dir)], in.Adapter.Info().ID)
		}
	}
	// swrm itself removes what is disabled for every CLI sharing the dir.
	disabled := func(toggles SectionToggles, key string) func(string) bool {
		return func(name string) bool {
			return !slices.ContainsFunc(sharers[key], func(id string) bool { return toggles.Enabled(id, name) })
		}
	}
	renamed := func(f itemFormat) (n int) {
		for _, it := range adopted {
			if it.Kind == f.kind && it.origin != "" && it.Path == f.path(it.Name) {
				n++
			}
		}
		return n
	}
	for _, in := range installed {
		id, label, t := in.Adapter.Info().ID, targetLabel(in.Adapter), in.Adapter.ConfigTargets()
		if f, ok := commandFormat(t.Commands); pullCommands && ok {
			for _, n := range pullBackItems(label, f, lock.Baseline(id, "commands", f.dir), itemMap(commands), disabled(m.Commands, itemsKey("commands", f.dir)), renamed(f), rep) {
				if !seen["command:"+n] {
					seen["command:"+n] = true
					dels = append(dels, gone{"command", n, label})
				}
			}
		}
		if f, ok := agentFormat(t.Agents); pullAgents && ok {
			for _, n := range pullBackItems(label, f, lock.Baseline(id, "agents", f.dir), itemMap(agents), disabled(m.Agents, itemsKey("agents", f.dir)), renamed(f), rep) {
				if !seen["agent:"+n] {
					seen["agent:"+n] = true
					dels = append(dels, gone{"agent", n, label})
				}
			}
		}
	}
	edited := l.pullItemEdits(l.itemDirs(installed, m, pullCommands, pullAgents), lock, map[string][]srcItem{"command": commands, "agent": agents}, dryRun, rep)
	for _, d := range dels {
		if by := edited[d.kind+":"+d.name]; len(by) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s %-11s %-24s deleted in %s but edited in %s — kept the edit", "store", d.kind, d.name, d.from, strings.Join(by, ", ")))
			continue
		}
		if held := l.Holders(d.kind, d.name, installed); len(held) > 0 {
			rep.Notes = append(rep.Notes, keptNote(d.kind, d.name, d.from, held))
			continue
		}
		line := fmt.Sprintf("%-12s %-11s %-24s ", "store", d.kind, d.name)
		if dryRun {
			line += "would be removed ← deleted in " + d.from
		} else {
			remove := l.RemoveCommand
			if d.kind == "agent" {
				remove = l.RemoveAgent
			}
			dest, err := remove(d.name)
			if err != nil {
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s %-11s %-24s deleted in %s but could not be removed from the store: %v", "store", d.kind, d.name, d.from, err))
				continue
			}
			line += "removed ← deleted in " + d.from + " (backup " + dest + ")"
		}
		rep.Lines = append(rep.Lines, line)
		drop := func(it srcItem) bool { return it.Name == d.name && it.Plugin == "" }
		if d.kind == "command" {
			commands = slices.DeleteFunc(commands, drop)
		} else {
			agents = slices.DeleteFunc(agents, drop)
		}
	}
	return commands, agents
}

// prepareExtras resolves the plugins, links them into the store, and works
// out precedence: a store item beats a plugin's of the same name, and a skill
// beats a command rendered as a skill.
func (l Layout) prepareExtras(installed []adapter.Installed, m *Manifest, skills []string, commands, agents []srcItem, badCommands map[string]bool, hold held, lock *Lock, opts SyncOptions, rep *SyncReport) (*extras, []string) {
	x := &extras{pluginRoot: map[string]string{}, native: map[string]map[string]bool{}, nativeUnread: map[string]bool{}, adoptedAway: map[string]bool{}, adoptedSkills: map[string]Adoptable{}, heldMCP: rep.heldMCP}
	plugins, notes, unread := pluginSources(installed)
	rep.Notes = append(rep.Notes, notes...)
	if unread {
		// An unreadable plugin list is unknown, not empty: keep what the last sync linked.
		if linked, err := l.LinkedPlugins(); err == nil {
			plugins = linked
		}
	}
	lines, err := l.syncPluginLinks(plugins, opts.DryRun)
	if err != nil {
		rep.Errs = append(rep.Errs, fmt.Errorf("plugin links: %w", err))
	}
	rep.Lines = append(rep.Lines, lines...)
	x.pc = l.readPluginContents(plugins)
	rep.Notes = append(rep.Notes, x.pc.Notes...)
	for _, p := range plugins {
		x.pluginRoot[p.Name] = p.Root
	}
	for _, in := range installed {
		label := targetLabel(in.Adapter)
		native, ok := nativePlugins(in.Adapter)
		x.native[label] = native
		if !ok {
			x.nativeUnread[label] = true
			rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s plugin list not read — plugin items already there stay, new ones are not written there this run", label))
		}
	}

	// A store copy of a plugin's skill freezes it at the version it was
	// copied from. --reconcile hands the name back to the plugin.
	taken := map[string]string{}
	for _, it := range x.pc.Skills {
		if first, dup := taken[it.Name]; dup {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s skill       %-24s plugin %s's is shadowed by plugin %s's", "store", it.Name, it.Plugin, first))
			continue
		}
		taken[it.Name] = it.Plugin
		if !slices.Contains(skills, it.Name) || !pluginReachesSkills(m, installed, it.Plugin, false) {
			x.pluginSkills = append(x.pluginSkills, it)
			continue
		}
		if !opts.Reconcile {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s skill       %-24s the store's copy shadows plugin %s's — `swrm skill remove %s` (or sync --reconcile) shares the plugin's live one", "store", it.Name, it.Plugin, it.Name))
			continue
		}
		line := fmt.Sprintf("%-12s skill       %-24s ", "store", it.Name)
		if opts.DryRun {
			line += "would be replaced by plugin " + it.Plugin + "'s"
		} else {
			dest, err := l.RemoveSkill(it.Name)
			if err != nil {
				rep.Errs = append(rep.Errs, fmt.Errorf("skill %s: %w", it.Name, err))
				continue
			}
			line += "replaced by plugin " + it.Plugin + "'s (backup " + dest + ")"
		}
		rep.Lines = append(rep.Lines, line)
		skills = slices.DeleteFunc(slices.Clone(skills), func(s string) bool { return s == it.Name })
		x.pluginSkills = append(x.pluginSkills, it)
	}

	merge := func(store []srcItem, fromPlugins []pluginItem, kind string) []srcItem {
		out := slices.Clone(store)
		for _, it := range fromPlugins {
			if i := slices.IndexFunc(out, func(s srcItem) bool { return s.Name == it.Name }); i >= 0 {
				by := "the store's"
				if out[i].Plugin != "" {
					by = "plugin " + out[i].Plugin + "'s"
				}
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s %-11s %-24s %s shadows plugin %s's", "store", kind, it.Name, by, it.Plugin))
				continue
			}
			content, err := l.pluginReadContent(it, x.pluginRoot[it.Plugin])
			if err != nil {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s %-11s %-24s plugin %s: %v", "store", kind, it.Name, it.Plugin, err))
				continue
			}
			out = append(out, srcItem{Name: it.Name, Content: content, Source: it.Path, Plugin: it.Plugin})
		}
		return out
	}
	x.storeCommands, x.storeAgents = itemMap(commands), itemMap(agents)
	x.commands = merge(commands, x.pc.Commands, "command")
	x.agents = merge(agents, x.pc.Agents, "agent")

	skillNames := map[string]bool{}
	for _, s := range skills {
		skillNames[s] = true
	}
	for _, it := range x.pluginSkills {
		if pluginReachesSkills(m, installed, it.Plugin, true) {
			skillNames[it.Name] = true
		}
	}
	asSkills := slices.ContainsFunc(installed, func(in adapter.Installed) bool {
		return in.Adapter.ConfigTargets().Commands.Format == adapter.CommandsAsSkills
	})
	for _, it := range x.commands {
		if !asSkills {
			break
		}
		if skillNames[it.Name] {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s command     %-24s is also a skill — CLIs without command files get the skill", "store", it.Name))
			continue
		}
		x.commandSkills = append(x.commandSkills, it)
	}
	if !hold["commands"] {
		if err := l.syncCommandSkills(x.commandSkills, badCommands, lock, commandSkillCLIs(installed), opts, rep); err != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("render commands as skills: %w", err))
		}
	}
	return x, skills
}

// heldPlugin reports whether a target whose plugin list could not be read
// keeps an item of plugin that is already there: unknown is not "none".
func (x *extras) heldPlugin(m *Manifest, id, label, plugin string) bool {
	return plugin != "" && x.nativeUnread[label] && m.Plugins.Enabled(id, plugin)
}

func (l Layout) commandSkillDir(name string) string {
	return filepath.Join(l.RenderDir(), "skills", name)
}

func commandSkill(it srcItem) string {
	return markMD(renderCommand(adapter.CommandsAsSkills, it.Name, it.Content), it.Source)
}

// pluginReachesSkills reports whether swrm links plugin's skills into at
// least one target's skills dir (asSkills: only CLIs running commands as skills).
func pluginReachesSkills(m *Manifest, installed []adapter.Installed, plugin string, asSkills bool) bool {
	return slices.ContainsFunc(installed, func(in adapter.Installed) bool {
		t := in.Adapter.ConfigTargets()
		return t.SkillsDir != "" && (!asSkills || t.Commands.Format == adapter.CommandsAsSkills) &&
			!nativeOrUnread(in.Adapter, plugin) && m.Plugins.Enabled(in.Adapter.Info().ID, plugin)
	})
}

func (x *extras) pluginOn(m *Manifest, id, label, plugin string) bool {
	return plugin == "" || (!x.nativeUnread[label] && !x.native[label][plugin] && m.Plugins.Enabled(id, plugin))
}

// skillWant is the link set for one target's skills dir: store skills, then
// plugin skills, then commands as skills.
func (l Layout) skillWant(x *extras, m *Manifest, a adapter.Adapter, skills []string, into map[string]string) {
	id, label, t := a.Info().ID, targetLabel(a), a.ConfigTargets()
	for _, s := range skills {
		if m.Skills.Enabled(id, s) {
			into[s] = l.SkillDir(s)
		}
	}
	for _, it := range x.pluginSkills {
		if _, has := into[it.Name]; !has && x.pluginOn(m, id, label, it.Plugin) && m.Skills.Enabled(id, it.Name) {
			into[it.Name] = it.Path
		} else if x.heldPlugin(m, id, label, it.Plugin) && m.Skills.Enabled(id, it.Name) {
			l.holdLink(t.SkillsDir, it.Name, it.Path, into)
		}
	}
	for name := range x.frozenSkills {
		l.holdLink(t.SkillsDir, name, l.SkillDir(name), into)
	}
	if t.Commands.Format != adapter.CommandsAsSkills {
		return
	}
	if x.hold["commands"] {
		// commands dir is missing: keep existing command-as-skill links untouched.
		if entries, err := os.ReadDir(t.SkillsDir); err == nil {
			renderPrefix := filepath.Join(l.RenderDir(), "skills") + string(filepath.Separator)
			for _, e := range entries {
				if owned, target := l.ownsLink(filepath.Join(t.SkillsDir, e.Name())); owned && strings.HasPrefix(filepath.Clean(target), renderPrefix) {
					if _, has := into[e.Name()]; !has {
						into[e.Name()] = target
					}
				}
			}
		}
		return
	}
	for _, it := range x.commandSkills {
		if _, has := into[it.Name]; !has && x.pluginOn(m, id, label, it.Plugin) && m.Commands.Enabled(id, it.Name) {
			into[it.Name] = l.commandSkillDir(it.Name)
		} else if x.heldPlugin(m, id, label, it.Plugin) && m.Commands.Enabled(id, it.Name) {
			l.holdLink(t.SkillsDir, it.Name, l.commandSkillDir(it.Name), into)
		}
	}
	for name := range x.frozen["commands"] {
		l.holdLink(t.SkillsDir, name, l.commandSkillDir(name), into)
	}
}

// holdLink keeps swrm's existing link for an item that could not be read this
// run, so a skill or command that is merely unreadable is not unlinked.
func (l Layout) holdLink(dir, name, src string, into map[string]string) {
	if _, has := into[name]; has || dir == "" {
		return
	}
	if owned, target := l.ownsLink(filepath.Join(dir, name)); owned && filepath.Clean(target) == filepath.Clean(src) {
		into[name] = src
	}
}

// itemPass is one target's commands or agents: its format and the items
// enabled for it.
type itemPass struct {
	f        itemFormat
	lockKey  string
	items    []srcItem
	store    map[string]string
	storeDir string
}

func (l Layout) itemPasses(x *extras, m *Manifest, a adapter.Adapter) []itemPass {
	id, label, t := a.Info().ID, targetLabel(a), a.ConfigTargets()
	enabled := func(f itemFormat, all []srcItem, toggles SectionToggles) []srcItem {
		var out []srcItem
		for _, it := range all {
			on := x.pluginOn(m, id, label, it.Plugin)
			if !on && x.heldPlugin(m, id, label, it.Plugin) {
				data, err := os.ReadFile(f.path(it.Name))
				on = err == nil && isManaged(string(data))
			}
			if on && toggles.Enabled(id, it.Name) {
				out = append(out, it)
			}
		}
		return out
	}
	var out []itemPass
	if f, ok := commandFormat(t.Commands); ok && !x.hold["commands"] {
		out = append(out, itemPass{f, "commands", enabled(f, x.commands, m.Commands), x.storeCommands, l.CommandsDir()})
	}
	if f, ok := agentFormat(t.Agents); ok && !x.hold["agents"] {
		out = append(out, itemPass{f, "agents", enabled(f, x.agents, m.Agents), x.storeAgents, l.AgentsDir()})
	}
	return out
}

func itemsKey(lockKey, dir string) string { return lockKey + ":" + physicalDir(dir) }

// sharedItems is one physical commands or agents dir, synced once for every
// target that resolves to it.
type sharedItems struct {
	want     map[string]string // union of what the sharers want; the first render wins
	sharers  [][2]string       // cli id, dir as that target names it
	done, ok bool
	base     map[string]LockItem // every sharer's baseline
	keep     []string            // hand-edited or not written: the old baseline stays
	unowned  map[string]bool
}

func (l Layout) sharedItemDirs(x *extras, m *Manifest, installed []adapter.Installed) map[string]*sharedItems {
	out := map[string]*sharedItems{}
	for _, in := range installed {
		for _, p := range l.itemPasses(x, m, in.Adapter) {
			key := itemsKey(p.lockKey, p.f.dir)
			sh := out[key]
			if sh == nil {
				sh = &sharedItems{want: map[string]string{}}
				out[key] = sh
			}
			sh.sharers = append(sh.sharers, [2]string{in.Adapter.Info().ID, p.f.dir})
			for name, c := range p.f.want(p.items) {
				if _, has := sh.want[name]; !has {
					sh.want[name] = c
				}
			}
		}
	}
	return out
}

// syncTargetItems writes one target's command and agent files and records
// their baselines.
func (l Layout) syncTargetItems(x *extras, m *Manifest, lock *Lock, a adapter.Adapter, shared map[string]*sharedItems, opts SyncOptions, rep *SyncReport) {
	id, label := a.Info().ID, targetLabel(a)
	for _, p := range l.itemPasses(x, m, a) {
		sh := shared[itemsKey(p.lockKey, p.f.dir)]
		if sh == nil {
			// The dir resolved differently once an earlier CLI created it.
			rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s %-11s %s appeared during this sync — run `swrm sync` again", label, p.f.kind, p.f.dir))
			continue
		}
		if physicalDir(p.f.dir) == physicalDir(p.storeDir) {
			if !sh.done {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s %-11s %s is the store's own %s dir — left alone", label, p.f.kind, p.f.dir, p.lockKey))
			}
			sh.done = true
			continue
		}
		for _, it := range p.items {
			if p.f.held(it.Name) {
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s %-11s %-24s not written: the CLI has a built-in agent of this name, which a file would replace", label, p.f.kind, it.Name))
			}
		}
		if !sh.done {
			sh.done = true
			sh.base = map[string]LockItem{}
			for _, s := range sh.sharers {
				for name, it := range lock.Baseline(s[0], p.lockKey, s[1]) {
					if _, has := sh.base[name]; !has {
						sh.base[name] = it
					}
				}
			}
			f := p.f
			f.beforeWrite = sync.OnceValue(func() error {
				pending := map[string]LockItem{}
				for name, content := range sh.want {
					it := LockItem{Fingerprint: HashPayload(content)}
					if src, inStore := p.store[name]; inStore {
						it.Source = HashPayload(src)
					}
					pending[name] = it
				}
				for _, s := range sh.sharers {
					lock.SetBaseline(s[0], pendingKind(p.lockKey), s[1], pending)
				}
				return lock.Save(l.LockPath())
			})
			acts, err := l.syncItemFiles(id, f, sh.want, sh.base, x.frozen[p.lockKey], opts.DryRun, opts.Reconcile, x.adoptedAway)
			if err != nil {
				rep.Errs = append(rep.Errs, fmt.Errorf("%s %s: %w", label, p.lockKey, err))
			}
			sh.ok = err == nil || len(acts) > 0
			sh.unowned = map[string]bool{}
			foreign := 0
			for _, act := range acts {
				switch act.Action {
				case "kept":
				case "skipped-foreign":
					sh.unowned[act.Skill] = true
					foreign++
				case "failed":
					sh.keep = append(sh.keep, act.Skill)
				case "unowned":
					sh.unowned[act.Skill] = true
					rep.Notes = append(rep.Notes, fmt.Sprintf(
						"%-12s %-11s %-24s carries swrm's marker but swrm did not write it (%s) — left as yours", label, p.f.kind, act.Skill, act.Detail))
				case "hand-edited":
					sh.keep = append(sh.keep, act.Skill)
					if !rep.itemConflicts[act.Detail] {
						rep.Notes = append(rep.Notes, handEditedNote(label, p.f.kind, act.Skill, act.Detail))
					}
				default:
					line := fmt.Sprintf("%-12s %-11s %-24s %s", label, p.f.kind, act.Skill, act.Action)
					if act.Detail != "" {
						line += " — " + act.Detail
					}
					rep.Lines = append(rep.Lines, line)
				}
			}
			if foreign > 0 {
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s %d %s(s) of your own with a store name, left alone (`swrm sync --reconcile` backs them up and writes the store's)", label, foreign, p.f.kind))
			}
		}
		if !opts.DryRun && sh.ok {
			base := lock.Baseline(id, p.lockKey, p.f.dir)
			keep := map[string]LockItem{}
			for _, name := range append(slices.Collect(maps.Keys(x.frozen[p.lockKey])), sh.keep...) {
				if it, has := base[name]; has {
					keep[name] = it
				} else if it, has := sh.base[name]; has {
					keep[name] = it
				} else {
					sh.unowned[name] = true
				}
			}
			lock.SetBaseline(id, pendingKind(p.lockKey), p.f.dir, nil)
			recordItemBaseline(lock, id, p.lockKey, p.f, p.store, keep, sh.unowned)
		}
	}
}

// targetDefs is the store's MCP servers plus the plugins' that this target
// does not load itself and what it holds that must stay. A plugin server
// never shadows a store one.
func (l Layout) targetDefs(x *extras, defs *MCPDefs, m *Manifest, a adapter.Adapter) *MCPDefs {
	id, label := a.Info().ID, targetLabel(a)
	if len(x.pc.MCP) == 0 && len(x.heldMCP[label]) == 0 {
		return defs
	}
	out := &MCPDefs{Servers: map[string]MCPDef{}}
	for name, def := range defs.Servers {
		out.Servers[name] = def
	}
	var owned map[string]MCPDef
	if x.nativeUnread[label] {
		owned, _, _, _ = l.managedMCP(a.ConfigTargets().MCP)
	}
	for name, pm := range x.pc.MCP {
		_, there := owned[name]
		if _, inStore := out.Servers[name]; !inStore && (x.pluginOn(m, id, label, pm.Plugin) || (there && x.heldPlugin(m, id, label, pm.Plugin))) {
			out.Servers[name] = pm.Def
		}
	}
	for name, def := range x.heldMCP[label] {
		if _, has := out.Servers[name]; !has {
			out.Servers[name] = def
		}
	}
	return out
}

// syncTargetPluginHooks carries plugin hooks into a CLI whose hook file takes
// their event in Claude's schema; the rest are collected as not portable.
func (l Layout) syncTargetPluginHooks(x *extras, m *Manifest, a adapter.Adapter, dryRun bool, unportable map[string][]string, rep *SyncReport) {
	id, label, t := a.Info().ID, targetLabel(a), a.ConfigTargets()
	if x.nativeUnread[label] {
		return // which of the hooks there still belong is unknown
	}
	var want []pluginHook
	for _, h := range x.pc.Hooks {
		if !x.pluginOn(m, id, label, h.Plugin) {
			continue
		}
		if t.Hooks.ConfigPath == "" || !slices.Contains(t.Hooks.PluginEvents, h.Event) {
			key := h.Plugin + " " + h.Event
			if !slices.Contains(unportable[key], label) {
				unportable[key] = append(unportable[key], label)
			}
			continue
		}
		want = append(want, h)
	}
	if t.Hooks.ConfigPath == "" || len(t.Hooks.PluginEvents) == 0 {
		return
	}
	changed, diff, err := l.syncPluginHooks(t.Hooks.ConfigPath, want, dryRun)
	switch {
	case err != nil:
		rep.fail(fmt.Errorf("%s plugin hooks: %w", label, err))
	case changed:
		rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s hooks       → %s (plugin hooks)", label, t.Hooks.ConfigPath))
		rep.addDiff(label, "hooks", diff)
	}
}

func unportableNotes(unportable map[string][]string) []string {
	keys := make([]string, 0, len(unportable))
	for k := range unportable {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		plugin, event, _ := strings.Cut(k, " ")
		out = append(out, fmt.Sprintf("plugin %s's %s hook not carried to %s (no matching hook event)", plugin, event, strings.Join(unportable[k], ", ")))
	}
	return out
}

// installedOf wraps adapters for the helpers that take the sync's view.
func installedOf(all []adapter.Adapter) []adapter.Installed {
	out := make([]adapter.Installed, 0, len(all))
	for _, a := range all {
		out = append(out, adapter.Installed{Adapter: a})
	}
	return out
}

// Plugins reads what the enabled plugins of every plugin-source CLI among all
// ship, without writing anything.
func (l Layout) Plugins(all []adapter.Adapter) PluginContents {
	plugins, notes, _ := pluginSources(installedOf(all))
	pc := l.readPluginContents(plugins)
	pc.Notes = append(notes, pc.Notes...)
	return pc
}

// ShadowedPluginSkills lists store skills that hide a plugin's skill of the
// same name: a copy frozen at whatever version it was taken from.
func (l Layout) ShadowedPluginSkills(pc PluginContents, m *Manifest, all []adapter.Adapter) []string {
	skills, _ := l.Skills()
	var out []string
	for _, it := range pc.Skills {
		if slices.Contains(skills, it.Name) && !slices.Contains(out, it.Name) && pluginReachesSkills(m, installedOf(all), it.Plugin, false) {
			out = append(out, it.Name)
		}
	}
	return out
}

// SyncMCPFor is SyncMCP with the plugins' servers that a sync would add for a.
func (l Layout) SyncMCPFor(a adapter.Adapter, pc PluginContents, m *Manifest, dryRun bool) (payload string, changed bool, diff string, err error) {
	t := a.ConfigTargets()
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return "", false, "", err
	}
	native, nativeOK := nativePlugins(a)
	x := &extras{pc: pc, native: map[string]map[string]bool{targetLabel(a): native}, nativeUnread: map[string]bool{targetLabel(a): !nativeOK}}
	return l.syncMCP(a.Info().ID, t, m, l.targetDefs(x, defs, m, a), nil, dryRun, false)
}

// ItemStatus counts how one CLI holds the store's enabled commands or agents
// (kind "command" or "agent"): written by swrm, the user's own file under the
// same name, or absent; stale counts the managed ones rendered from an older
// store item. applicable is false when the CLI has no such files; a CLI that
// runs commands as skills is judged by its skill links.
func (l Layout) ItemStatus(kind string, cliID string, t adapter.ConfigTargets, m *Manifest, lock *Lock) (managed, foreign, missing, stale int, applicable bool) {
	var f itemFormat
	var ok bool
	names, toggles := []string(nil), m.Agents
	if kind == "command" {
		names, _ = l.Commands()
		toggles = m.Commands
		if t.Commands.Format == adapter.CommandsAsSkills && t.SkillsDir != "" {
			skills, _ := l.Skills()
			for _, n := range names {
				if !toggles.Enabled(cliID, n) || slices.Contains(skills, n) {
					continue
				}
				switch owned, _ := l.ownsLink(filepath.Join(t.SkillsDir, n)); {
				case owned:
					managed++
					content, err := os.ReadFile(l.CommandPath(n))
					render, _ := os.ReadFile(filepath.Join(l.commandSkillDir(n), "SKILL.md"))
					if err == nil && string(render) != commandSkill(srcItem{Name: n, Content: string(content), Source: l.CommandPath(n)}) {
						stale++
					}
				case fileExists(filepath.Join(t.SkillsDir, n)):
					foreign++
				default:
					missing++
				}
			}
			return managed, foreign, missing, stale, true
		}
		f, ok = commandFormat(t.Commands)
	} else {
		names, _ = l.Agents()
		f, ok = agentFormat(t.Agents)
	}
	if !ok {
		return 0, 0, 0, 0, false
	}
	base, source := lock.Baseline(cliID, kind+"s", f.dir), l.CommandPath
	if kind == "agent" {
		source = l.AgentPath
	}
	for _, n := range names {
		if !toggles.Enabled(cliID, n) || f.held(n) {
			continue
		}
		data, err := os.ReadFile(f.path(n))
		switch {
		case err != nil:
			missing++
		case isManaged(string(data)):
			managed++
			content, err := os.ReadFile(source(n))
			want := f.want([]srcItem{{Name: n, Content: string(content), Source: source(n)}})[n]
			it, synced := base[n]
			// A hand edit is left alone by sync, and a dir several CLIs share holds another's render.
			if err == nil && string(data) != want &&
				(!synced || it.Fingerprint == HashPayload(string(data)) && it.Source != HashPayload(string(content))) {
				stale++
			}
		default:
			foreign++
		}
	}
	return managed, foreign, missing, stale, true
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

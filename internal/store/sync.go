// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// detectTimeout bounds the CLIs' version checks, as doctor and handoff do.
const detectTimeout = 10 * time.Second

// SyncOptions controls one pass of the engine.
type SyncOptions struct {
	DryRun bool
	// Adopt pulls everything Discover found into the store before
	// materializing, so it reaches every other CLI in the same pass. Two-way
	// sync always adopts; this matters only with OneWay.
	Adopt bool
	// OneWay turns off the backwards half: nothing is adopted unless Adopt is
	// set, and edits or deletions made inside a CLI are overwritten from the
	// store instead of pulled into it.
	OneWay bool
	// Reconcile takes ownership of foreign unmanaged items (e.g. converting
	// identical or duplicate foreign skill dirs to symlinks, and taking over
	// colliding MCP servers in CLIs).
	Reconcile bool
	// SwrmBinary is the absolute path generated hook entries invoke.
	SwrmBinary string
	// Registry is the adapter set the engine iterates over. It exists
	// so sync has no hidden dependency on the package-level registry.
	Registry adapter.Registry
	// Homes lists the variants that launch a CLI with a home of their own;
	// each becomes a sync target beside the CLI's default home. Called once
	// per pass, so a slow or failing variant store never blocks the default
	// homes.
	Homes func() ([]ProfileHome, error)
}

// SyncReport is what one pass did and what it is waiting on.
type SyncReport struct {
	Lines []string
	// Notes are standing conditions rather than changes — they must not make
	// an unchanged sync look like it did something.
	Notes   []string
	Adopted []Adoptable
	// Pending is what was found but not adopted, because adoption is a
	// decision the user makes.
	Pending []Adoptable
	// Diffs carry the unified diff behind each dry-run line, so "would
	// change" is inspectable before anything is written. Empty on real runs.
	Diffs []SyncDiff
	Errs  []error

	// heldMCP is target label → the user's entries the forward pass leaves in place.
	heldMCP map[string]map[string]MCPDef
	// itemConflicts are the edited command and agent files a Note already names.
	itemConflicts map[string]bool
}

func (r *SyncReport) holdMCP(label, name string, def MCPDef) {
	if r.heldMCP == nil {
		r.heldMCP = map[string]map[string]MCPDef{}
	}
	if r.heldMCP[label] == nil {
		r.heldMCP[label] = map[string]MCPDef{}
	}
	r.heldMCP[label][name] = def
}

// SyncDiff is one file a dry-run would change.
type SyncDiff struct {
	CLI  string // "store" for the canonical side
	Kind string // rules | mcp | hooks | permissions | settings | models
	Text string
}

// fail records an error; a vendor file that changed under swrm is a Note, not a failure.
func (r *SyncReport) fail(err error) {
	if errors.Is(err, ErrFileChanged) {
		r.Notes = append(r.Notes, err.Error())
		return
	}
	r.Errs = append(r.Errs, err)
}

func (r SyncReport) Changed() bool { return len(r.Lines) > 0 || len(r.Adopted) > 0 }

func (r *SyncReport) addDiff(cli, kind, text string) {
	if text != "" {
		r.Diffs = append(r.Diffs, SyncDiff{CLI: cli, Kind: kind, Text: text})
	}
}

// Sync is the whole engine: adopt what the CLIs have that the store doesn't,
// pull back what was edited or deleted inside a CLI since the last sync, pull
// the canonical rules from the primary CLI, then materialize the store into
// every installed CLI.
//
// Both `swrm sync` and the TUI call this, so the loop exists once.
//
// Installed adapters come from opts.Registry when it is set, otherwise from the package-level registry.
func (l Layout) Sync(ctx context.Context, opts SyncOptions) (SyncReport, error) {
	var rep SyncReport
	var lock *Lock
	var err error
	// A CLI's --version can hang: ask before taking the lock, under a deadline, so it never holds an edit up.
	dctx, cancel := context.WithTimeout(ctx, detectTimeout)
	detected := installedFromOptions(dctx, opts)
	cancel()
	// Cut short, detection reads every CLI as uninstalled.
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	if !opts.DryRun {
		if err := os.MkdirAll(l.Root, 0o755); err != nil {
			return rep, err
		}
		// Every TUI launch syncs in the background; two at once would each
		// read-modify-write the same vendor files and drop the other's work.
		// A dry run writes nothing, so it neither needs the lock nor may
		// create its file.
		unlock, err := l.lockSync(ctx)
		if err != nil {
			return rep, err
		}
		defer unlock()
	}
	lock, err = LoadLock(l.LockPath())
	if err != nil {
		return rep, err
	}
	// Judged before Init: a source that is gone is unknown, never "no items".
	problems := l.SourceProblems(lock)
	hold := heldKinds(problems)
	for _, p := range problems {
		rep.Errs = append(rep.Errs, p)
	}
	if !opts.DryRun {
		if err := l.initDirs(hold); err != nil {
			return rep, err
		}
	}
	m, err := LoadManifest(l.ManifestPath())
	if err != nil {
		return rep, err
	}
	// An explicit sync is the opt-in that lets later launches sync on their own.
	if !m.Exists && !opts.DryRun {
		if err := m.Save(l.ManifestPath()); err != nil {
			return rep, err
		}
	}
	// Read under the lock: a setting flipped since the caller looked still counts.
	opts.OneWay = opts.OneWay || m.Sync.OneWay
	opts.Adopt = opts.Adopt || m.Sync.Adopt
	installed, profilesRead := withProfileHomes(detected, opts, &rep)
	l.settlePending(lock, installed)

	// 1. Backwards: what do the CLIs have that the store doesn't? The same
	// server is usually configured in several CLIs, and adopting it once
	// gives it to all of them, so it is one item, not one per CLI.
	var found []Adoptable
	seen := map[string]int{}
	for _, in := range installed {
		a := in.Adapter
		for _, it := range l.Discover(targetLabel(a), a.ConfigTargets()) {
			if it.Skip != "" {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s %-11s %-24s not shared: %s", it.CLI, it.Kind, it.Name, it.Skip))
				continue
			}
			if hold[it.Kind+"s"] || (it.Kind == "mcp" && hold["mcp"]) {
				continue
			}
			key := it.Kind + ":" + it.Name
			if i, dup := seen[key]; dup {
				found[i].alsoIn = append(found[i].alsoIn, it.CLI)
				if it.Kind == "mcp" && !sameDef(found[i].def, it.def) {
					rep.Notes = append(rep.Notes, fmt.Sprintf(
						"%-12s mcp         %s differs in %s — kept %s's", "store", it.Name, it.CLI, found[i].CLI))
				}
				continue
			}
			seen[key] = len(found)
			found = append(found, it.respectToggle(m))
		}
	}
	if opts.Adopt || !opts.OneWay {
		if !opts.DryRun {
			adopted, err := l.Adopt(found)
			if err != nil {
				rep.Errs = append(rep.Errs, fmt.Errorf("adopt: %w", err))
			}
			rep.Adopted = adopted
			for _, it := range adopted {
				rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s %-11s %-24s adopted from %s",
					"store", it.Kind, it.Name, it.CLI))
				rep.Notes = appendDroppedNote(rep.Notes, it)
			}
		} else {
			for _, it := range found {
				rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s %-11s %-24s would adopt from %s",
					"store", it.Kind, it.Name, it.CLI))
				rep.Notes = appendDroppedNote(rep.Notes, it)
			}
		}
	} else {
		rep.Pending = found
	}

	// Edits and deletions made inside a CLI since the last sync come back into
	// the store, and the forward pass below then carries them everywhere.
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return rep, err
	}
	skills, frozenSkills, err := l.skillScan()
	if err != nil {
		return rep, err
	}
	for _, name := range slices.Sorted(maps.Keys(frozenSkills)) {
		rep.Notes = append(rep.Notes, fmt.Sprintf(
			"%-12s skill       %-24s cannot be read in the store: %v — its links are left as they are", "store", name, frozenSkills[name]))
	}
	if opts.DryRun && (opts.Adopt || !opts.OneWay) {
		// The real run adopts before loading; the dry run must push the same.
		for _, it := range found {
			switch it.Kind {
			case "mcp":
				if _, ok := defs.Servers[it.Name]; !ok {
					defs.Servers[it.Name] = it.def
				}
			case "skill":
				if !slices.Contains(skills, it.Name) {
					skills = append(skills, it.Name)
				}
			}
		}
		sort.Strings(skills)
	}
	// A pull that could not be saved leaves defs ahead of the store and skill
	// deletions unhandled. Pushing now would revert the edit it failed to save
	// and relink a skill just deleted, so both sit this run out.
	mcpHeld, skillsHeld := hold["mcp"], hold["skills"]
	if !opts.OneWay && (!mcpHeld || !skillsHeld) {
		var pullErr error
		if skills, pullErr = l.pullBack(installed, m, lock, defs, skills, !mcpHeld, !skillsHeld, opts.DryRun, &rep); pullErr != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("pull back: %w", pullErr))
			mcpHeld, skillsHeld = true, true
		} else if !mcpHeld && !opts.DryRun && l.settleDefs(lock, installed, defs) {
			// Saved before any CLI is written: a sync killed between CLIs left
			// the rest with old Defs, read next time as a store edit.
			if err := lock.Save(l.LockPath()); err != nil {
				return rep, err
			}
		}
	}
	commands, badCommands, err := l.storeItems(l.CommandsDir(), l.Commands, &rep)
	if err != nil {
		return rep, err
	}
	agents, badAgents, err := l.storeItems(l.AgentsDir(), l.Agents, &rep)
	if err != nil {
		return rep, err
	}
	if opts.DryRun && (opts.Adopt || !opts.OneWay) {
		commands, agents = l.withFound(commands, found, "command"), l.withFound(agents, found, "agent")
	}
	if !opts.OneWay && (!hold["commands"] || !hold["agents"]) {
		taken := rep.Adopted
		if opts.DryRun {
			taken = found
		}
		commands, agents = l.pullBackAllItems(installed, m, lock, taken, commands, agents, !hold["commands"], !hold["agents"], opts.DryRun, &rep)
	}
	x, skills := l.prepareExtras(installed, m, skills, commands, agents, badCommands, hold, lock, opts, &rep)
	for _, name := range slices.Sorted(maps.Keys(x.pc.MCP)) {
		if _, inStore := defs.Servers[name]; inStore {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s mcp         %-24s the store's shadows plugin %s's", "store", name, x.pc.MCP[name].Plugin))
		}
	}
	x.frozen = map[string]map[string]bool{"commands": badCommands, "agents": badAgents}
	x.frozenSkills = frozenSkills
	x.hold = hold
	if opts.DryRun && (opts.Adopt || !opts.OneWay) {
		for _, it := range found {
			if it.lossless && (it.Kind == "command" || it.Kind == "agent") {
				x.adoptedAway[it.Path] = true
			}
			if it.Kind == "skill" {
				x.adoptedSkills[it.Name] = it
			}
		}
	}

	// 2. Rules travel from one primary file into the store, never merged.
	primary := m.Rules.PrimaryCLI()
	primaryRules := ""
	var ids []string
	for _, a := range registryFromOptions(opts) {
		ids = append(ids, a.Info().ID)
		if a.Info().ID == primary {
			primaryRules = a.ConfigTargets().RulesFile
		}
	}
	primaryErr := m.Rules.Validate(ids)
	var canonicalRules string
	if primaryErr != nil {
		rep.Errs = append(rep.Errs, primaryErr)
	} else {
		pullFrom := primaryRules
		if opts.OneWay {
			pullFrom = ""
		}
		var changed bool
		var diff string
		canonicalRules, changed, diff, err = l.pullRules(pullFrom, opts.DryRun)
		if err != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("rules from %s: %w", primary, err))
			canonicalRules, _ = l.CanonicalRules()
		} else if changed {
			rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s rules       ← %s", "store", primaryRules))
			rep.addDiff("store", "rules", diff)
		}
	}

	models := l.pullModels(installed, lock, hold, opts, &rep)
	_, policyErr := hooks.Load(l.HookPolicyPath())
	policyHeld := hold["hooks"] || policyErr != nil

	// 3. Forwards: materialize into every CLI. A skills dir several CLIs
	// resolve to is synced once, for all of them.
	skillSharers := map[string][]string{}
	skillWant := map[string]map[string]string{}
	builtin := map[string]map[string]int{} // dir → name → sharers bundling it
	for _, in := range installed {
		t := in.Adapter.ConfigTargets()
		if dir := physicalDir(t.SkillsDir); dir != "" {
			skillSharers[dir] = append(skillSharers[dir], in.Adapter.Info().ID)
			if skillWant[dir] == nil {
				skillWant[dir] = map[string]string{}
				builtin[dir] = map[string]int{}
			}
			l.skillWant(x, m, in.Adapter, skills, skillWant[dir])
			for name := range BuiltinSkills(t.BuiltinSkillsDir) {
				builtin[dir][name]++
			}
		}
	}
	// A skill every CLI on a dir bundles itself would load twice there.
	for _, dir := range slices.Sorted(maps.Keys(builtin)) {
		for _, name := range slices.Sorted(maps.Keys(builtin[dir])) {
			if _, want := skillWant[dir][name]; want && builtin[dir][name] == len(skillSharers[dir]) {
				delete(skillWant[dir], name)
				unique := slices.Clone(skillSharers[dir])
				slices.Sort(unique)
				unique = slices.Compact(unique)
				rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s skill       %-24s is built into %s — not linked there", "store", name, strings.Join(unique, ", ")))
			}
		}
	}
	unportable := map[string][]string{}
	skillsResult := map[string]bool{}
	sharedItems := l.sharedItemDirs(x, m, installed)
	for _, in := range installed {
		a := in.Adapter
		id := a.Info().ID
		label := targetLabel(a)
		t := a.ConfigTargets()
		if err := ctx.Err(); err != nil {
			return rep, err // earlier CLIs' baselines are already saved
		}
		models.push(a)

		var actions []SkillAction
		skillsOK, mcpOK, mcpFailed := !skillsHeld, !mcpHeld, false
		if dir := physicalDir(t.SkillsDir); dir != "" && dir == physicalDir(l.SkillsDir()) {
			if _, seen := skillsResult[dir]; !seen {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s skills %s is the store's own skills dir — left alone", label, t.SkillsDir))
				skillsResult[dir] = false
			}
			skillsOK = false
		} else if !skillsHeld {
			if prevOK, seen := skillsResult[dir]; seen {
				skillsOK = prevOK
			} else {
				if actions, err = l.syncSkillsShared(id, t.SkillsDir, skillWant[dir], opts.DryRun, opts.Reconcile, x.adoptedSkills); err != nil {
					rep.Errs = append(rep.Errs, fmt.Errorf("%s skills: %w", label, err))
					skillsOK = false
				}
				skillsResult[dir] = skillsOK
			}
		}
		for _, dir := range t.LegacySkillsDirs {
			if _, active := skillSharers[physicalDir(dir)]; active {
				continue // another CLI materializes into this dir
			}
			legacy, err := l.unlinkSkills(id, dir, opts.DryRun, x.adoptedSkills)
			if err != nil {
				rep.Errs = append(rep.Errs, fmt.Errorf("%s skills (legacy %s): %w", label, dir, err))
			}
			actions = append(actions, legacy...)
		}
		// A collision with the user's own directory is a standing condition,
		// not an action: reporting one line per skill on every launch buries
		// the lines that describe actual changes. It gets a count.
		foreign := 0
		for _, act := range actions {
			switch act.Action {
			case "kept", "disabled":
			case "skipped-foreign":
				foreign++
			default:
				line := fmt.Sprintf("%-12s skill       %-24s %s", label, act.Skill, act.Action)
				if act.Detail != "" {
					line += " — " + act.Detail
				}
				rep.Lines = append(rep.Lines, line)
			}
		}
		if foreign > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s %d skipped-foreign (your own directories, left alone; `swrm sync --reconcile` backs them up and links the store's copy)", label, foreign))
		}

		// The primary owns its own rules file, and other CLIs often symlink
		// straight to it. Writing a managed block into either would stack a
		// copy of the rules inside the file they came from.
		switch {
		case primaryErr != nil:
			// without a known primary, any of these files may be it
		case (id == primary && !isProfile(a)) || SameFile(t.RulesFile, primaryRules):
			// nothing to do — this file already is the canonical rules
		default:
			note, err := l.guardHandEditedRules(lock, id, label, t, canonicalRules, opts.DryRun)
			if err != nil {
				// No backup of the hand edit, so the block is left as it is.
				rep.Errs = append(rep.Errs, fmt.Errorf("%s rules: %w", label, err))
				break
			}
			if payload, changed, diff, err := l.syncRules(t, canonicalRules, opts.DryRun); err != nil {
				if note != "" && !opts.DryRun {
					rep.Notes = append(rep.Notes, strings.Replace(note, " — overwritten, ", " — sync failed, ", 1))
				}
				rep.fail(fmt.Errorf("%s rules: %w", label, err))
			} else if payload != "" {
				if note != "" {
					rep.Notes = append(rep.Notes, note)
				}
				if changed {
					rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s rules       → %s", label, t.RulesFile))
					rep.addDiff(label, "rules", diff)
				}
				if !opts.DryRun {
					lock.Record(id, "rules", t.RulesFile, payload)
				}
			}
		}

		if !mcpHeld {
			for _, name := range l.HandEditedMCP(t.MCP) {
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s mcp         %-24s has settings swrm can't model; left as yours", label, name))
			}
			moved := "moved"
			if opts.DryRun {
				moved = "would be moved"
			}
			servers, base := l.targetDefs(x, defs, m, a), lock.Baseline(id, "mcp", t.MCP.Path)
			known := knownServer(servers, base)
			stray := l.strayManagedTables(t.MCP, known)
			orphans := l.orphanedSubTables(id, t.MCP, m, servers, known)
			lostMarker := l.lostMarkerNote(lock, label, t.MCP, opts.DryRun)
			if payload, changed, diff, err := l.syncMCP(id, t, m, servers, base, opts.DryRun, opts.Reconcile); err != nil {
				rep.fail(fmt.Errorf("%s mcp: %w", label, err))
				mcpOK, mcpFailed = false, true
			} else {
				for _, table := range stray {
					rep.Notes = append(rep.Notes, fmt.Sprintf(
						"%-12s mcp         %s sat inside swrm's managed block in %s — %s after it, unchanged", label, table, t.MCP.Path, moved))
				}
				if len(orphans) > 0 {
					rep.Notes = append(rep.Notes, fmt.Sprintf(
						"%-12s mcp         %s in %s goes with its server, which is off or gone — Codex does not start on a sub-table alone (backup in %s)", label, strings.Join(orphans, ", "), t.MCP.Path, l.BackupsDir()))
				}
				if lostMarker != "" {
					rep.Notes = append(rep.Notes, lostMarker)
				}
				if changed {
					rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s mcp         → %s", label, t.MCP.Path))
					rep.addDiff(label, "mcp", diff)
				}
				if !opts.DryRun {
					lock.Set(id, "mcp", t.MCP.Path, payload)
				}
			}
		}

		if hold["hooks"] {
			// the policy is unknown: the guard stays as it is
		} else if t.Hooks.Contract == adapter.HooksPermissionMap {
			if r, err := l.SyncPermissionMap(id, t, lock.Baseline(id, "hooks", t.Hooks.ConfigPath), opts.DryRun); err != nil {
				rep.fail(fmt.Errorf("%s hooks: %w", label, err))
			} else {
				rep.Notes = append(rep.Notes, r.Notes...)
				if r.Changed {
					rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s hooks       → %s (permission.bash)", label, t.Hooks.ConfigPath))
					rep.addDiff(label, "hooks", r.Diff)
				}
				if !opts.DryRun {
					lock.Set(id, "hooks", t.Hooks.ConfigPath, r.Payload)
					lock.SetBaseline(id, "hooks", t.Hooks.ConfigPath, r.Items)
				}
			}
		} else if payload, changed, diff, err := l.SyncHooks(id, t, opts.SwrmBinary, opts.DryRun); errors.Is(err, ErrHookBinaryNotAbsolute) {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s hooks not written: swrm binary %q is not an installed one — install swrm first, or set SWRM_BIN to its full path", label, opts.SwrmBinary))
		} else if err != nil {
			rep.fail(fmt.Errorf("%s hooks: %w", label, err))
		} else {
			if changed {
				rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s hooks       → %s", label, t.Hooks.ConfigPath))
				rep.addDiff(label, "hooks", diff)
			}
			if !opts.DryRun {
				lock.Set(id, "hooks", t.Hooks.ConfigPath, payload)
			}
		}
		l.syncTargetPluginHooks(x, m, a, opts.DryRun, unportable, &rep)
		added, would := l.syncClaudeProfileSettings(installed, a, lock, policyHeld, models.planned, opts.DryRun, &rep)
		models.inherited(a, added)
		if !hold["hooks"] {
			l.syncTargetPermissions(lock, a, would, opts.DryRun, &rep)
		}
		l.syncTargetItems(x, m, lock, a, sharedItems, opts, &rep)

		acts, errs := l.linkMemory(label, t, opts.DryRun, opts.Reconcile)
		rep.Errs = append(rep.Errs, errs...)
		for _, act := range acts {
			name := act.Target
			if name == t.MemoryDir {
				name = filepath.Base(name)
			}
			switch act.Action {
			case "skipped-foreign":
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s memory %s not linked: %s", label, act.Target, act.Detail))
			case "kept":
			default:
				line := fmt.Sprintf("%-12s memory      %-24s %s", label, name, act.Action)
				if act.Detail != "" {
					line += " — " + act.Detail
				}
				rep.Lines = append(rep.Lines, line)
			}
		}
		if !opts.DryRun {
			l.recordBaseline(lock, id, t, defs, mcpOK, mcpFailed, skillsOK)
			if err := lock.Save(l.LockPath()); err != nil {
				return rep, err
			}
		}
	}

	// Sync only adds to the user's MEMORY.md; dead links are pruned by an
	// explicit `swrm memory fix`, never in the background.
	added, dead, err := l.ReconcileIndex(opts.DryRun, false)
	if err != nil {
		rep.fail(fmt.Errorf("memory index reconcile: %w", err))
	} else {
		for _, f := range added {
			rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s memory      %-24s indexed in MEMORY.md", "store", f))
		}
		if len(dead) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf("MEMORY.md links %d missing topic(s) (%s) — `swrm memory fix` removes every line with no live link", len(dead), strings.Join(dead, ", ")))
		}
	}
	rep.Notes = append(rep.Notes, unportableNotes(unportable)...)
	rep.Notes = append(rep.Notes, l.surfaceNotes(installed, primary, primaryRules, opts.OneWay || primaryErr != nil)...)
	if opts.DryRun {
		return rep, nil
	}
	l.pruneBackups(time.Now())
	installedIDs := map[string]bool{}
	for _, in := range installed {
		installedIDs[in.Adapter.Info().ID] = true
	}
	undetectedPresent := map[string]bool{}
	for _, a := range registryFromOptions(opts) {
		id := a.Info().ID
		if !installedIDs[id] && a.Info().Binary != "" {
			if _, found := adapter.FindBinary(a.Info().Binary); found {
				undetectedPresent[id] = true
			}
		}
	}
	// Without the profile list, every profile home looks like a former target.
	lock.ForgetBaselines(func(cli, path string) bool {
		if !profilesRead || undetectedPresent[cli] || cli == renderCLI {
			return true
		}
		return slices.ContainsFunc(installed, func(in adapter.Installed) bool {
			t := in.Adapter.ConfigTargets()
			return in.Adapter.Info().ID == cli && (path == t.MCP.Path || path == t.SkillsDir || path == t.RulesFile || path == t.Hooks.ConfigPath || path == t.Permissions.Path || path == t.MemoryDir || path == t.Models.Path || slices.Contains(t.LegacyMemoryDirs, path) ||
				(path != "" && (path == t.Commands.Dir || path == t.Agents.Dir)))
		})
	})
	return rep, lock.Save(l.LockPath())
}

// lostMarkerNote says that a sync puts back the marker `codex mcp add|remove`
// deleted from swrm's block, or "".
func (l Layout) lostMarkerNote(lock *Lock, label string, spec adapter.MCPConfigSpec, dryRun bool) string {
	if spec.Format != adapter.MCPTOMLTable {
		return ""
	}
	raw, content, err := l.codexConfig(spec)
	if err != nil || raw == content {
		return ""
	}
	rebuilt := "rebuilt"
	if dryRun {
		rebuilt = "would be rebuilt"
	}
	from := " from the servers of the last sync"
	if len(lock.mcpBaseline(spec.Path)) == 0 {
		from = "; no sync recorded its servers, so they count as yours"
	}
	return fmt.Sprintf("%-12s mcp         swrm's block in %s had lost a marker (`codex mcp add|remove` deletes it) — %s%s", label, spec.Path, rebuilt, from)
}

// guardHandEditedRules backs a CLI's rules file up before the sync overwrites
// a managed block that no longer holds what swrm last wrote there. Rules are
// edited in the primary file; an edit inside a block is otherwise lost without
// a trace.
func (l Layout) guardHandEditedRules(lock *Lock, id, label string, t adapter.ConfigTargets, canonical string, dryRun bool) (string, error) {
	i := lock.index(id, "rules", t.RulesFile)
	if i < 0 || lock.Entries[i].Path != t.RulesFile || lock.Entries[i].Hash == "" || strings.TrimSpace(canonical) == "" {
		return "", nil
	}
	entry := lock.Entries[i]
	data, err := os.ReadFile(t.RulesFile)
	if err != nil {
		return "", nil
	}
	block, has := ExtractBlock(string(data), MarkdownMarkers)
	if !has || HashPayload(block) == entry.Hash || block == strings.Trim(canonical, "\n") {
		return "", nil
	}
	if dryRun {
		return fmt.Sprintf("%-12s rules block in %s edited by hand — would be overwritten (a backup is made first)", label, t.RulesFile), nil
	}
	dest, err := backup(l.BackupsDir(), t.RulesFile)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%-12s rules block in %s edited by hand — overwritten, backup at %s; edit the primary rules file to change them", label, t.RulesFile, dest), nil
}

// registryFromOptions is every registered adapter, installed or not: the
// primary's rules file must be known even when its CLI is not detected, or a
// target symlinked to it would be written through.
func registryFromOptions(opts SyncOptions) []adapter.Adapter {
	if all := opts.Registry.All(); all != nil {
		return all
	}
	return adapter.All()
}

// installedFromOptions resolves the installed adapters for a sync pass: opts.Registry when set,
// otherwise the package-level registry.
func installedFromOptions(ctx context.Context, opts SyncOptions) []adapter.Installed {
	if opts.Registry.All() != nil {
		return opts.Registry.Installed(ctx)
	}
	return adapter.InstalledAll(ctx)
}

func (l Layout) lockSync(ctx context.Context) (func(), error) {
	return filelock.Acquire(ctx, filepath.Join(l.Root, ".sync.lock"))
}

// Locked runs fn under the sync lock. Every store mutation goes through it:
// a sync loads the store before its pull and saves after, so an edit landing
// in between would be overwritten.
func (l Layout) Locked(ctx context.Context, fn func() error) error {
	if err := os.MkdirAll(l.Root, 0o755); err != nil {
		return err
	}
	unlock, err := l.lockSync(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// EditMCPDefs loads, changes and saves the MCP store under the sync lock.
func (l Layout) EditMCPDefs(ctx context.Context, fn func(*MCPDefs) error) error {
	return l.Locked(ctx, func() error {
		if err := l.sourceGone("mcp"); err != nil {
			return err
		}
		defs, err := l.LoadMCPDefs()
		if err != nil {
			return err
		}
		before := defs.names()
		if err := fn(defs); err != nil {
			return err
		}
		if err := l.forgetToggles("mcp", removedFrom(before, defs)...); err != nil {
			return err
		}
		return defs.Save(l)
	})
}

func removedFrom(before []string, defs *MCPDefs) []string {
	return slices.DeleteFunc(before, func(n string) bool { _, ok := defs.Servers[n]; return ok })
}

func appendDroppedNote(notes []string, it Adoptable) []string {
	if len(it.dropped) == 0 {
		return notes
	}
	return append(notes, fmt.Sprintf("%-12s %-11s %-24s shared from %s without %s — the other CLIs get it without those settings",
		"store", it.Kind, it.Name, it.CLI, strings.Join(it.dropped, ", ")))
}

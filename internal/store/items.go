// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// Commands and agents are single markdown files in the store, in Claude
// Code's format. Unlike skills they are written into each CLI as real files,
// converted to its own format and marked as swrm's: whether every CLI follows
// a symlinked command or agent file is not established, and a file it skips
// silently is a feature that is not there.

func (l Layout) CommandPath(name string) string { return filepath.Join(l.CommandsDir(), name+".md") }
func (l Layout) AgentPath(name string) string   { return filepath.Join(l.AgentsDir(), name+".md") }

// Commands lists the store's slash commands.
func (l Layout) Commands() ([]string, error) { return listItems(l.CommandsDir()) }

// Agents lists the store's subagents.
func (l Layout) Agents() ([]string, error) { return listItems(l.AgentsDir()) }

func listItems(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".md")
		if ok && !e.IsDir() && ValidSkillName(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// RemoveCommand moves a command into the backups directory, like RemoveSkill.
func (l Layout) RemoveCommand(name string) (string, error) {
	return l.removeItem("commands", name, l.CommandPath(name))
}

// RemoveAgent moves an agent into the backups directory, like RemoveSkill.
func (l Layout) RemoveAgent(name string) (string, error) {
	return l.removeItem("agents", name, l.AgentPath(name))
}

func (l Layout) removeItem(kind, name, path string) (string, error) {
	if !ValidSkillName(name) {
		return "", fmt.Errorf("%q is not a usable name", name)
	}
	if _, err := os.ReadFile(path); err != nil {
		return "", fmt.Errorf("no %s %q in the store", strings.TrimSuffix(kind, "s"), name)
	}
	if err := l.forgetToggles(strings.TrimSuffix(kind, "s"), name); err != nil {
		return "", err
	}
	dest, err := backupAs(l.BackupsDir(), path, filepath.Join(kind, filepath.Base(path)), false)
	if err != nil {
		return "", err
	}
	return dest, os.Remove(path)
}

// srcItem is a command or agent as the forward pass materializes it: the
// store's copy, or a plugin's with its root resolved.
type srcItem struct {
	Name    string
	Content string
	Source  string // where to edit it, named in the marker
	Plugin  string
}

// loadItems reads the named store files; one that cannot be read is skipped
// with a note rather than stopping the sync.
func (l Layout) loadItems(dir string, names []string, rep *SyncReport) ([]srcItem, map[string]bool) {
	var out []srcItem
	unreadable := map[string]bool{}
	for _, name := range names {
		path := filepath.Join(dir, name+".md")
		data, err := os.ReadFile(path)
		if err != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s %-11s %-24s skipped: %v", "store", filepath.Base(dir), name, err))
			unreadable[name] = true
			continue
		}
		out = append(out, srcItem{Name: name, Content: string(data), Source: path})
	}
	return out, unreadable
}

// itemFormat abstracts the commands and agents targets of one CLI.
type itemFormat struct {
	kind   string // "command" | "agent"
	dir    string
	ext    string // ".md", ".toml", or "" for a directory holding file
	file   string
	render func(name, content string) string
	toml   bool
	// reserved names the CLI's built-in agents: never written, shared or pulled back.
	reserved func(string) bool
	// beforeWrite runs ahead of every write in a sync.
	beforeWrite func() error
}

func commandFormat(spec adapter.CommandsSpec) (itemFormat, bool) {
	if spec.Dir == "" || (spec.Format != adapter.CommandsClaudeMD && spec.Format != adapter.CommandsOpenCodeMD) {
		return itemFormat{}, false
	}
	return itemFormat{kind: "command", dir: spec.Dir, ext: ".md", render: func(name, c string) string {
		return renderCommand(spec.Format, name, c)
	}}, true
}

func agentFormat(spec adapter.AgentsSpec) (itemFormat, bool) {
	f := itemFormat{kind: "agent", dir: spec.Dir, ext: ".md", render: func(name, c string) string {
		return renderAgent(spec.Format, name, c)
	}, reserved: spec.Reserves}
	switch spec.Format {
	case adapter.AgentsCodexTOML:
		f.ext, f.toml = ".toml", true
	case adapter.AgentsAgyDir:
		f.ext, f.file = "", "agent.md"
	case adapter.AgentsClaudeMD, adapter.AgentsOpenCodeMD:
	default:
		return itemFormat{}, false
	}
	return f, spec.Dir != ""
}

func (f itemFormat) held(name string) bool { return f.reserved != nil && f.reserved(name) }

func (f itemFormat) path(name string) string {
	if f.ext == "" {
		return filepath.Join(f.dir, name, f.file)
	}
	return filepath.Join(f.dir, name+f.ext)
}

func (f itemFormat) mark(content, source string) string {
	if f.toml {
		return markTOML(content, source)
	}
	return markMD(content, source)
}

// entries maps each item name in the target dir to its file. ok is false
// when the dir exists but cannot be read: that is "unknown", never "empty".
func (f itemFormat) entries() (map[string]string, bool) {
	des, err := os.ReadDir(f.dir)
	if err != nil {
		return map[string]string{}, os.IsNotExist(err)
	}
	out := map[string]string{}
	for _, e := range des {
		if f.ext == "" {
			if !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
				continue
			}
			// Only a missing file means absent; any other error is an unknown item, listed as present.
			if _, err := os.Lstat(filepath.Join(f.dir, e.Name(), f.file)); err == nil || !os.IsNotExist(err) {
				out[e.Name()] = filepath.Join(f.dir, e.Name(), f.file)
			}
			continue
		}
		name, ok := strings.CutSuffix(e.Name(), f.ext)
		if ok && !e.IsDir() {
			out[name] = filepath.Join(f.dir, e.Name())
		}
	}
	return out, true
}

// isLink reports whether the item at path is a symlink (or sits in a linked
// directory): swrm never writes through one.
func (f itemFormat) isLink(path string) bool {
	return linkEntry(path) != "" || (f.ext == "" && linkEntry(filepath.Dir(path)) != "")
}

// linkEntry is p when it is a symlink, else "".
func linkEntry(p string) string {
	if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return p
	}
	return ""
}

// want renders every item for this target, marked as swrm's.
func (f itemFormat) want(items []srcItem) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		if f.held(it.Name) {
			continue
		}
		out[it.Name] = f.mark(f.render(it.Name, it.Content), it.Source)
	}
	return out
}

func (f itemFormat) remove(name string) error {
	if err := os.Remove(f.path(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if f.ext == "" {
		_ = os.Remove(filepath.Join(f.dir, name)) // only when empty
	}
	return nil
}

// afterItemWrite is a test seam: a sync killed between a write and the lock's save.
var afterItemWrite func(path string)

func (f itemFormat) write(name, content string) error {
	if f.beforeWrite != nil {
		if err := f.beforeWrite(); err != nil {
			return err
		}
	}
	err := writeFileAtomic(f.path(name), []byte(content), 0o644)
	if afterItemWrite != nil {
		afterItemWrite(f.path(name))
	}
	return err
}

// syncItemFiles makes the target dir hold exactly want among swrm's own
// files. A managed file edited by hand since the last sync (its hash no longer
// matches the baseline) is left as is and reported; the user's own files are
// never touched unless reconcile, which backs them up first.
//
// adoptedAway names the files a dry run's adoption would have removed, so it
// reports what the real run writes after adopting.
// frozen names store items that could not be read: their files are not touched.
// An item that fails is an action too; no actions with an error means the dir
// could not be read.
func (l Layout) syncItemFiles(cliID string, f itemFormat, want map[string]string, base map[string]LockItem, frozen map[string]bool, dryRun, reconcile bool, adoptedAway map[string]bool) ([]SkillAction, error) {
	existing, ok := f.entries()
	if !ok {
		return nil, fmt.Errorf("cannot read %s", f.dir)
	}
	adopted := map[string]bool{}
	for name, path := range existing {
		if adoptedAway[path] {
			delete(existing, name)
			adopted[name] = true
		}
	}
	want = maps.Clone(want)
	for name := range frozen {
		delete(existing, name)
		delete(want, name)
	}
	var actions []SkillAction
	act := func(name, action, detail string) {
		actions = append(actions, SkillAction{CLI: cliID, Skill: name, Action: action, Detail: detail})
	}
	handEdited := func(name, data string) bool {
		b, has := base[name]
		return !reconcile && has && b.Fingerprint != "" && HashPayload(data) != b.Fingerprint
	}
	// One item that fails must not keep the others from being written.
	var errs []error
	try := func(name string, err error) {
		if err != nil {
			errs = append(errs, err)
			act(name, "failed", "")
		}
	}
	present := func(name, path string) error {
		content, desired := want[name]
		if f.isLink(path) {
			switch {
			case desired && reconcile:
				if !dryRun {
					if _, err := backup(l.BackupsDir(), path); err != nil {
						return err
					}
					if err := os.Remove(cmp.Or(linkEntry(path), filepath.Dir(path))); err != nil {
						return err
					}
					if err := f.write(name, content); err != nil {
						return err
					}
				}
				act(name, "written", "replaced your symlink (backup created)")
			case desired:
				act(name, "skipped-foreign", path)
			}
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		data := string(raw)
		managed := isManaged(data)
		_, inBase := base[name]
		switch {
		case managed && desired && data == content:
			act(name, "kept", "")
		case managed && handEdited(name, data):
			act(name, "hand-edited", path)
		case managed && desired && !reconcile && !inBase && renamedOrCopied(name, data):
			act(name, "skipped-foreign", path)
		case managed && desired:
			if !dryRun {
				if err := l.backupIfEdited(path, data, base[name]); err != nil {
					return err
				}
				if err := f.write(name, content); err != nil {
					return err
				}
			}
			act(name, "updated", "")
		case managed:
			if !inBase {
				act(name, "unowned", path) // not what the last sync wrote here
				return nil
			}
			if !dryRun {
				if err := l.backupIfEdited(path, data, base[name]); err != nil {
					return err
				}
				if err := f.remove(name); err != nil {
					return err
				}
			}
			act(name, "removed", "")
		case desired && (sameText(data, stripMarker(content)) || reconcile):
			detail := "took over an identical file"
			if !sameText(data, stripMarker(content)) {
				detail = "replaced your file (backup created)"
				if !dryRun {
					if _, err := backup(l.BackupsDir(), path); err != nil {
						return err
					}
				}
			}
			if !dryRun {
				if err := f.write(name, content); err != nil {
					return err
				}
			}
			act(name, "written", detail)
		case desired:
			act(name, "skipped-foreign", path)
		}
		return nil
	}
	for name, path := range existing {
		try(name, present(name, path))
	}
	for name, content := range want {
		if _, has := existing[name]; has {
			continue
		}
		// On a case-insensitive volume `Deploy.md` is `deploy.md`: whatever is there is the user's.
		if st, err := os.Lstat(f.path(name)); err == nil && !st.IsDir() && !adopted[name] {
			act(name, "skipped-foreign", f.path(name))
			continue
		}
		if !dryRun {
			if err := f.write(name, content); err != nil {
				try(name, err)
				continue
			}
		}
		act(name, "written", "")
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].Skill < actions[j].Skill })
	return actions, errors.Join(errs...)
}

// recordItemBaseline remembers what each managed file held after the forward
// pass, and the store item it came from (Source), so the next sync can tell a
// deletion in the CLI from an edit in the store. A file left alone as
// hand-edited keeps its old baseline (keep), or the next sync would take the
// edit for swrm's own output and overwrite it.
// backupIfEdited keeps a managed file whose content is not what swrm last
// wrote (a hand edit overwritten under --reconcile, or one with no baseline to
// tell) before it is replaced or removed.
func (l Layout) backupIfEdited(path, data string, b LockItem) error {
	if b.Fingerprint != "" && HashPayload(data) == b.Fingerprint {
		return nil
	}
	_, err := backup(l.BackupsDir(), path)
	return err
}

func recordItemBaseline(lock *Lock, id, lockKind string, f itemFormat, store map[string]string, keep map[string]LockItem, unowned map[string]bool) {
	existing, ok := f.entries()
	if !ok {
		return
	}
	items := map[string]LockItem{}
	for name, path := range existing {
		data, err := os.ReadFile(path)
		if err != nil || f.isLink(path) || !isManaged(string(data)) || unowned[name] {
			continue
		}
		if prev, ok := keep[name]; ok {
			items[name] = prev
			continue
		}
		it := LockItem{Fingerprint: HashPayload(string(data))}
		if content, inStore := store[name]; inStore {
			it.Source = HashPayload(content)
		}
		items[name] = it
	}
	lock.SetBaseline(id, lockKind, f.dir, items)
}

// pendingKind is the lock kind that holds what a sync is about to write into
// an items dir, saved before the first write. A sync killed before it could
// save its baselines leaves it behind.
func pendingKind(lockKey string) string { return lockKey + "-pending" }

// settlePending folds what a killed sync wrote into the baselines: a file that
// holds exactly what was about to be written is swrm's, not a hand edit.
func (l Layout) settlePending(lock *Lock, installed []adapter.Installed) {
	settle := func(id, lockKey string, f itemFormat) {
		pending := lock.Baseline(id, pendingKind(lockKey), f.dir)
		if len(pending) == 0 {
			return
		}
		base := maps.Clone(lock.Baseline(id, lockKey, f.dir))
		if base == nil {
			base = map[string]LockItem{}
		}
		for name, it := range pending {
			if data, err := os.ReadFile(f.path(name)); err == nil && HashPayload(string(data)) == it.Fingerprint {
				base[name] = it
			}
		}
		lock.SetBaseline(id, lockKey, f.dir, base)
		lock.SetBaseline(id, pendingKind(lockKey), f.dir, nil)
	}
	settle(renderCLI, renderKind, l.renderFormat())
	for _, in := range installed {
		id, t := in.Adapter.Info().ID, in.Adapter.ConfigTargets()
		if f, ok := commandFormat(t.Commands); ok {
			settle(id, "commands", f)
		}
		if f, ok := agentFormat(t.Agents); ok {
			settle(id, "agents", f)
		}
	}
}

// pullBackItems finds the store commands or agents deleted inside one CLI
// since the last sync. A plugin's items have no Source in the baseline and are
// never deletions; an item edited in the store since then is kept. renamed
// counts the files this sync adopted under a new name.
func pullBackItems(label string, f itemFormat, base map[string]LockItem, store map[string]string, disabled func(string) bool, renamed int, rep *SyncReport) []string {
	if len(base) == 0 {
		return nil
	}
	existing, ok := f.entries()
	if !ok {
		return nil
	}
	ownedLeft := 0
	stuck := map[string]string{} // store item → its renamed file, which could not be adopted
	for name, path := range existing {
		if data, err := os.ReadFile(path); err == nil && !f.isLink(path) && isManaged(string(data)) {
			ownedLeft++
			_, inBase := base[name]
			if _, inStore := store[name]; !inBase && !inStore {
				stuck[markedOrigin(string(data))] = name
			}
		}
	}
	var gone []string
	live := 0
	for name, it := range base {
		content, inStore := store[name]
		if !inStore || it.Source == "" || disabled(name) || f.held(name) {
			continue
		}
		live++
		if _, has := existing[name]; has {
			continue
		}
		if alias, ok := stuck[name]; ok {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s %-11s %-24s renamed to %q in %s — a rename is not a deletion; the store's copy is restored under its own name", "store", f.kind, name, alias, label))
			continue
		}
		if HashPayload(content) != it.Source {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s %-11s %-24s deleted in %s but edited in the store — kept the edit", "store", f.kind, name, label))
			continue
		}
		gone = append(gone, name)
	}
	if isReset(len(gone), live, ownedLeft, 0, renamed) {
		rep.Notes = append(rep.Notes, fmt.Sprintf(
			"%-12s every swrm %s is gone from %s — treated as a reset, not %d deletion(s); they will be restored", label, f.kind, f.dir, len(gone)))
		return nil
	}
	sort.Strings(gone)
	return gone
}

// discoverItems finds commands or agents a CLI holds that the store does not.
// A file with swrm's marker counts only under another name than the item it
// was rendered from, in a dir with a baseline that does not list it: that is
// the user's rename or copy. Under its own name it is swrm's leftover.
func (l Layout) discoverItems(cliID string, f itemFormat, canonical func(name, src string) (string, bool), inStore []string, baseline func() map[string]LockItem) []Adoptable {
	existing, _ := f.entries()
	have := map[string]bool{}
	for _, n := range inStore {
		have[n] = true
	}
	var found []Adoptable
	for name, path := range existing {
		if have[name] {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || f.isLink(path) {
			continue
		}
		src, origin := string(data), ""
		if isManaged(src) {
			if !renamedOrCopied(name, src) {
				continue
			}
			if _, inBase := baseline()[name]; inBase || len(baseline()) == 0 {
				continue
			}
			src, origin = stripMarker(src), markedOrigin(src)
		}
		if f.held(name) {
			found = append(found, Adoptable{Kind: f.kind, CLI: cliID, Name: name, Path: path,
				Skip: "the CLI's built-in agent name — your file overrides it there only, so it is not shared"})
			continue
		}
		if !ValidSkillName(name) {
			found = append(found, Adoptable{Kind: f.kind, CLI: cliID, Name: name, Path: path,
				Skip: "not a valid name (lowercase letters, digits and hyphens) — rename it to share it"})
			continue
		}
		content, lossless := canonical(name, src)
		if origin != "" && !lossless {
			_, lossless = canonical(origin, src) // only the name inside is still the old one
		}
		if content == "" {
			found = append(found, Adoptable{Kind: f.kind, CLI: cliID, Name: name, Path: path, Skip: "could not be read as a " + f.kind})
			continue
		}
		entry := path
		if f.ext == "" {
			entry = filepath.Dir(path)
			if des, err := os.ReadDir(entry); err != nil || len(des) != 1 {
				lossless = false // the dir holds more than the agent file
			}
		}
		it := Adoptable{Kind: f.kind, CLI: cliID, Name: name, Path: path, entry: entry, content: content, lossless: lossless, origin: origin}
		if f.kind == "agent" {
			it.dropped = droppedAgentKeys(src, f.toml)
		}
		if origin != "" {
			l.fromOrigin(&it, f, src, markedSource(string(data)))
		}
		found = append(found, it)
	}
	return found
}

// renamedOrCopied reports whether a managed file sits under another name than
// the item swrm rendered it from.
func renamedOrCopied(name, content string) bool {
	origin := markedOrigin(content)
	return origin != "" && origin != name
}

// fromOrigin completes an item found under a new name from the store or plugin
// item it was rendered from: the CLI's copy lacks the keys its render left out.
func (l Layout) fromOrigin(it *Adoptable, f itemFormat, src, source string) {
	it.content = renameMD(it.content, it.origin, it.Name)
	path := l.CommandPath(it.origin)
	if f.kind == "agent" {
		path = l.AgentPath(it.origin)
	}
	if !fileExists(path) && strings.HasPrefix(filepath.Clean(source), l.PluginsDir()+string(filepath.Separator)) {
		path = source
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	orig := string(data)
	renamed := renameMD(orig, it.origin, it.Name)
	if sameText(src, f.render(it.origin, orig)) || sameText(src, f.render(it.Name, renamed)) {
		it.content, it.dropped = renamed, droppedAgentKeys(renamed, false)
		if f.kind != "agent" {
			it.dropped = nil
		}
		return
	}
	if f.kind == "agent" && f.render(it.origin, orig) != orig {
		it.dropped = append(it.dropped, droppedAgentKeys(orig, false)...)
		slices.Sort(it.dropped)
		it.dropped = slices.Compact(it.dropped)
	}
}

// droppedAgentKeys lists what an agent file sets beyond the name, description
// and instructions the store keeps (and the keys a render adds back itself).
func droppedAgentKeys(src string, isTOML bool) []string {
	var keys []string
	if isTOML {
		var doc map[string]any
		if toml.Unmarshal([]byte(src), &doc) != nil {
			return nil
		}
		for k := range doc {
			if k != "name" && k != "description" && k != "developer_instructions" {
				keys = append(keys, k)
			}
		}
	} else {
		for _, k := range parseMD(src).keys {
			if k != "name" && k != "description" && k != "mode" && k != "subagent" {
				keys = append(keys, k)
			}
		}
	}
	slices.Sort(keys)
	return keys
}

// adoptItem writes a discovered command or agent into the store. When the
// CLI's own copy is exactly what swrm would write there, it is backed up and
// removed so the forward pass replaces it with the managed file; otherwise it
// stays the user's, and only the other CLIs get the store's copy.
func (l Layout) adoptItem(it Adoptable) error {
	dst := l.CommandPath(it.Name)
	if it.Kind == "agent" {
		dst = l.AgentPath(it.Name)
	}
	if _, err := os.Stat(dst); err != nil {
		if err := writeFileAtomic(dst, []byte(it.content), 0o644); err != nil {
			return err
		}
	}
	if !it.lossless || it.entry == "" {
		return nil
	}
	if _, err := backup(l.BackupsDir(), it.entry); err != nil {
		return err
	}
	return os.RemoveAll(it.entry)
}

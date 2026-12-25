// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// renderCLI and renderKind key the lock entry of the commands rendered as
// skills: one dir in swrm's state, linked into every CLI without command files.
const (
	renderCLI  = "store"
	renderKind = "renders"
)

func (l Layout) renderFormat() itemFormat {
	return itemFormat{kind: "command", dir: filepath.Join(l.RenderDir(), "skills"), file: "SKILL.md", render: func(name, c string) string {
		return renderCommand(adapter.CommandsAsSkills, name, c)
	}}
}

func commandSkillCLIs(installed []adapter.Installed) string {
	var out []string
	for _, in := range installed {
		if in.Adapter.ConfigTargets().Commands.Format == adapter.CommandsAsSkills {
			out = append(out, targetLabel(in.Adapter))
		}
	}
	return strings.Join(out, ", ")
}

func handEditedNote(label, kind, name, path string) string {
	return fmt.Sprintf("%-12s %-11s %-24s edited by hand in %s — left as is; edit the store's copy, or sync --reconcile to overwrite", label, kind, name, path)
}

// itemDir is one physical dir of command or agent files and every CLI on it.
type itemDir struct {
	lockKey string
	formats []itemFormat
	sharers [][2]string // lock's cli id, dir as that target names it
	labels  []string
	enabled func(name string) bool
}

func (l Layout) itemDirs(installed []adapter.Installed, m *Manifest, commands, agents bool) []*itemDir {
	var out []*itemDir
	byKey := map[string]*itemDir{}
	ids := map[string][]string{}
	add := func(id, label, lockKey string, f itemFormat, toggles SectionToggles, lockID, storeDir string) {
		if physicalDir(f.dir) == physicalDir(storeDir) {
			return
		}
		key := itemsKey(lockKey, f.dir)
		d := byKey[key]
		if d == nil {
			d = &itemDir{lockKey: lockKey, enabled: func(name string) bool {
				return slices.ContainsFunc(ids[key], func(id string) bool { return toggles.Enabled(id, name) })
			}}
			byKey[key] = d
			out = append(out, d)
		}
		ids[key] = append(ids[key], id)
		d.formats = append(d.formats, f)
		if s := [2]string{lockID, f.dir}; !slices.Contains(d.sharers, s) {
			d.sharers = append(d.sharers, s)
		}
		d.labels = append(d.labels, label)
	}
	for _, in := range installed {
		id, label, t := in.Adapter.Info().ID, targetLabel(in.Adapter), in.Adapter.ConfigTargets()
		if f, ok := commandFormat(t.Commands); ok && commands {
			add(id, label, "commands", f, m.Commands, id, l.CommandsDir())
		} else if commands && t.Commands.Format == adapter.CommandsAsSkills {
			add(id, label, renderKind, l.renderFormat(), m.Commands, renderCLI, l.CommandsDir())
		}
		if f, ok := agentFormat(t.Agents); ok && agents {
			add(id, label, "agents", f, m.Agents, id, l.AgentsDir())
		}
	}
	return out
}

func (d *itemDir) baseline(lock *Lock) map[string]LockItem {
	out := map[string]LockItem{}
	for _, s := range d.sharers {
		for name, it := range lock.Baseline(s[0], d.lockKey, s[1]) {
			if _, has := out[name]; !has {
				out[name] = it
			}
		}
	}
	return out
}

func (d *itemDir) settle(lock *Lock, name string, it LockItem) {
	for _, s := range d.sharers {
		base := maps.Clone(lock.Baseline(s[0], d.lockKey, s[1]))
		if base == nil {
			base = map[string]LockItem{}
		}
		base[name] = it
		lock.SetBaseline(s[0], d.lockKey, s[1], base)
	}
}

type editState int

const (
	editPullable editState = iota
	editSettled            // the file says what the store says
	editMoved              // the store changed since the last sync too
	editForeign            // holds something the store form cannot
)

// itemEdit is one managed file that is no longer what swrm wrote.
type itemEdit struct {
	dir        *itemDir
	path, data string
	state      editState
	merged     string
}

// editOf judges the file of name in d against its baseline; ok is false when
// it is untouched, not swrm's, or not the store's to take back.
func (d *itemDir) editOf(name, content string, it LockItem) (e itemEdit, ok bool) {
	f := d.formats[0]
	path := f.path(name)
	if it.Source == "" || it.Fingerprint == "" || !d.enabled(name) || f.held(name) || f.isLink(path) {
		return e, false
	}
	raw, err := os.ReadFile(path)
	data := string(raw)
	if err != nil || !isManaged(data) || HashPayload(data) == it.Fingerprint {
		return e, false
	}
	e = itemEdit{dir: d, path: path, data: data, state: editForeign}
	text := stripMarker(data)
	if slices.ContainsFunc(d.formats, func(f itemFormat) bool { return f.saysStore(name, content, text) }) {
		e.state = editSettled
		return e, true
	}
	if HashPayload(content) != it.Source {
		e.state = editMoved
		return e, true
	}
	source := markedSource(data)
	for _, f := range d.formats {
		// Only against the very text swrm wrote can a difference be the user's.
		if HashPayload(f.mark(f.render(name, content), source)) != it.Fingerprint {
			continue
		}
		if merged, ok := f.mergeEdit(name, content, text); ok {
			e.state, e.merged = editPullable, merged
		}
		break
	}
	return e, true
}

// pullItemEdits writes edits made in a CLI into the store and into items, by
// the rules pullBack has for MCP servers. It returns who edited what, whether
// or not the edit was taken.
func (l Layout) pullItemEdits(dirs []*itemDir, lock *Lock, items map[string][]srcItem, dryRun bool, rep *SyncReport) map[string][]string {
	edited := map[string][]string{}
	settled := false
	for _, kind := range []string{"command", "agent"} {
		for i := range items[kind] {
			item := &items[kind][i]
			var edits, moved []itemEdit
			settle := func(e itemEdit) {
				f := e.dir.formats[0]
				if !dryRun && !slices.ContainsFunc(e.dir.formats, func(f itemFormat) bool { return sameText(stripMarker(e.data), f.render(item.Name, item.Content)) }) {
					// Its comments and layout do not survive the rewrite.
					rel := filepath.Base(e.path)
					if f.ext == "" {
						rel = filepath.Join(item.Name, rel)
					}
					if _, err := backupAs(l.BackupsDir(), e.path, rel, false); err != nil {
						rep.Errs = append(rep.Errs, fmt.Errorf("back up %s: %w", e.path, err))
						return
					}
				}
				e.dir.settle(lock, item.Name, LockItem{Fingerprint: HashPayload(e.data), Source: HashPayload(item.Content)})
				settled = true
			}
			for _, d := range dirs {
				if d.formats[0].kind != kind {
					continue
				}
				it, has := d.baseline(lock)[item.Name]
				if !has {
					continue
				}
				e, ok := d.editOf(item.Name, item.Content, it)
				if !ok {
					continue
				}
				if e.state != editSettled {
					edited[kind+":"+item.Name] = append(edited[kind+":"+item.Name], d.labels...)
				}
				switch e.state {
				case editPullable:
					edits = append(edits, e)
				case editSettled:
					settle(e)
				case editMoved:
					if d.lockKey != renderKind { // syncCommandSkills says what became of it
						moved = append(moved, e)
					}
				}
			}
			conflict := func(es []itemEdit, why, then string) {
				if rep.itemConflicts == nil {
					rep.itemConflicts = map[string]bool{}
				}
				for _, e := range es {
					rep.itemConflicts[e.path] = true
				}
				rep.Notes = append(rep.Notes, fmt.Sprintf(
					"%-12s %-11s %-24s %s %s — kept the store's version; %s", "store", kind, item.Name, why, editors(es), then))
			}
			if len(moved) > 0 {
				conflict(moved, "changed in the store and in", "sync --reconcile overwrites the edit")
			}
			if len(edits) == 0 {
				continue
			}
			if slices.ContainsFunc(edits[1:], func(e itemEdit) bool { return !sameStoreItem(e.merged, edits[0].merged) }) {
				conflict(edits, "edited differently in", "sync --reconcile overwrites the edits")
				continue
			}
			merged, verb := edits[0].merged, "edited"
			if dryRun {
				verb = "would be edited"
				rep.addDiff("store", kind, dryRunDiff(item.Source, item.Content, merged))
			} else if err := l.replaceStoreItem(kind, item.Source, merged); err != nil {
				rep.Errs = append(rep.Errs, fmt.Errorf("%s %s edited in %s: %w", kind, item.Name, editors(edits), err))
				continue
			}
			rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s %-11s %-24s %s ← %s", "store", kind, item.Name, verb, editors(edits)))
			if kind == "agent" {
				had := droppedAgentKeys(item.Content, false)
				lost := slices.DeleteFunc(droppedAgentKeys(merged, false), func(k string) bool { return slices.Contains(had, k) })
				rep.Notes = appendDroppedNote(rep.Notes, Adoptable{Kind: kind, CLI: editors(edits), Name: item.Name, dropped: lost})
			}
			item.Content = merged
			for _, e := range edits {
				settle(e)
			}
		}
	}
	// Saved before any CLI is written: the edit is in the store now.
	if settled && !dryRun {
		if err := lock.Save(l.LockPath()); err != nil {
			rep.Errs = append(rep.Errs, err)
		}
	}
	return edited
}

func editors(es []itemEdit) string {
	var out []string
	for _, e := range es {
		out = append(out, e.dir.labels...)
	}
	return strings.Join(out, ", ")
}

func (l Layout) replaceStoreItem(kind, path, content string) error {
	if _, err := backupAs(l.BackupsDir(), path, filepath.Join(kind+"s", filepath.Base(path)), false); err != nil {
		return err
	}
	return writeFileAtomic(path, []byte(content), 0o644)
}

// fields reads a CLI's file (without its marker) as frontmatter and body.
func (f itemFormat) fields(text string) (mdDoc, bool) {
	if !f.toml {
		return parseMD(text), true
	}
	var doc map[string]any
	if toml.Unmarshal([]byte(text), &doc) != nil {
		return mdDoc{}, false
	}
	d := mdDoc{fields: map[string]string{}, raw: map[string]string{}}
	for _, k := range slices.Sorted(maps.Keys(doc)) {
		s, isString := doc[k].(string)
		if !isString && (k == "description" || k == "developer_instructions") {
			return mdDoc{}, false
		}
		if k == "developer_instructions" {
			d.body = s
			continue
		}
		d.keys = append(d.keys, k)
		d.fields[k], d.raw[k] = s, fmt.Sprint(doc[k])
	}
	return d, true
}

// value is a key's scalar, or its lines when it holds a list or map.
func (d mdDoc) value(k string) string {
	if v := d.fields[k]; v != "" {
		return v
	}
	return d.raw[k]
}

func (d mdDoc) has(k string) bool { return slices.Contains(d.keys, k) }

func (d mdDoc) sameKeys(o mdDoc) bool {
	return len(d.keys) == len(o.keys) && !slices.ContainsFunc(d.keys, func(k string) bool { return !o.has(k) || d.value(k) != o.value(k) })
}

// core is a body without the blank edges a render adds or drops.
func (f itemFormat) core(body string) string {
	if f.toml {
		return strings.TrimSpace(body)
	}
	return strings.Trim(strings.ReplaceAll(body, "\r\n", "\n"), "\r\n")
}

// sameItem reports whether two files in f's format say the same thing.
func (f itemFormat) sameItem(a, b string) bool {
	da, okA := f.fields(a)
	db, okB := f.fields(b)
	return okA && okB && da.sameKeys(db) && f.core(da.body) == f.core(db.body)
}

func sameStoreItem(a, b string) bool {
	da, db := parseMD(a), parseMD(b)
	return da.sameKeys(db) && strings.TrimSpace(da.body) == strings.TrimSpace(db.body)
}

// saysStore reports whether text holds the store item as f shows it. Where that
// is the store file itself, comments and layout count too.
func (f itemFormat) saysStore(name, content, text string) bool {
	render := f.render(name, content)
	if render == content {
		return sameText(text, content)
	}
	return f.sameItem(text, render)
}

// mergeEdit applies what differs between f's render of the store item and text
// onto the store item. ok is false when the result would not render back to
// text: the edit holds something the store form cannot, so none of it is taken.
func (f itemFormat) mergeEdit(name, content, text string) (merged string, ok bool) {
	last := f.render(name, content)
	store := parseMD(content)
	was, okWas := f.fields(last)
	now, okNow := f.fields(text)
	if !okWas || !okNow || (f.core(now.body) == "" && f.core(was.body) != "") || (store.close > 0 && !f.toml && now.close == 0) {
		return "", false
	}
	if last == content {
		merged = strings.TrimRight(text, "\r\n") + content[len(strings.TrimRight(content, "\r\n")):]
	} else {
		merged = content
		if core := f.core(now.body); core != f.core(was.body) {
			merged = f.setBody(merged, core)
		}
		for _, k := range slices.Concat(was.keys, slices.DeleteFunc(slices.Clone(now.keys), was.has)) {
			if now.has(k) == was.has(k) && now.value(k) == was.value(k) {
				continue
			}
			if !was.has(k) && store.has(k) {
				return "", false // the store holds a value this CLI is never shown
			}
			merged = setKey(merged, k, now.fields[k])
		}
	}
	if isManaged(merged) || claudeLosesKeys(f.kind, store, merged) || !f.sameItem(f.render(name, merged), text) {
		return "", false
	}
	return merged, true
}

// claudeLosesKeys reports whether merged gains a provider/model id that makes
// Claude's render leave out settings the store item has.
func claudeLosesKeys(kind string, store mdDoc, merged string) bool {
	if kind != "command" || strings.Contains(store.fields["model"], "/") || !strings.Contains(parseMD(merged).fields["model"], "/") {
		return false
	}
	kept := parseMD(renderCommand(adapter.CommandsClaudeMD, "", merged))
	return slices.ContainsFunc(store.keys, func(k string) bool { return !kept.has(k) && k != "agent" && k != "subtask" })
}

func newlineOf(src string) string {
	if first, _, _ := strings.Cut(src, "\n"); strings.HasSuffix(first, "\r") {
		return "\r\n"
	}
	return "\n"
}

// setBody replaces the text below src's frontmatter, keeping the blank lines
// around it.
func (f itemFormat) setBody(src, core string) string {
	lines := strings.SplitAfter(src, "\n")
	head, old := "", src
	if d := parseMD(src); d.close > 0 {
		head, old = strings.Join(lines[:d.close+1], ""), strings.Join(lines[d.close+1:], "")
	}
	nl := newlineOf(src)
	core = strings.ReplaceAll(core, "\n", nl)
	cutset := "\r\n"
	if f.toml {
		cutset = " \t\r\n"
	}
	inner := strings.TrimLeft(old, cutset)
	lead := old[:len(old)-len(inner)]
	was := strings.TrimRight(inner, cutset)
	tail := inner[len(was):]
	first := func(s string) string { l, _, _ := strings.Cut(s, "\n"); return strings.TrimRight(l, "\r") }
	if first(was) != first(core) {
		lead = lead[:strings.LastIndex(lead, "\n")+1] // an indent belongs to the line it was on
	}
	if was == "" {
		lead, tail = "", nl
		if head != "" {
			head, lead = strings.TrimRight(head, "\r\n")+nl, nl
		}
	}
	return head + lead + core + tail
}

// setKey changes one frontmatter key of src, touching only its own lines; an
// empty value removes it.
func setKey(src, key, value string) string {
	d, nl := parseMD(src), newlineOf(src)
	line := ""
	switch {
	case value == "":
	case key == "name" || key == "description":
		line = key + ": " + yamlString(value) + nl
	default:
		line = key + ": " + yamlScalar(value) + nl
	}
	if d.close == 0 {
		if line == "" {
			return src
		}
		return "---" + nl + line + "---" + nl + nl + strings.TrimLeft(src, "\r\n")
	}
	lines := strings.SplitAfter(src, "\n")
	from, to := d.close, d.close
	if at, has := d.spans[key]; has {
		from, to = at[0], at[1]
	}
	out := strings.Join(lines[:from], "") + line + strings.Join(lines[to:], "")
	if line == "" && parseMD(out).has(key) {
		return setKey(out, key, "") // a duplicate above it
	}
	return out
}

// syncCommandSkills keeps the render dir holding exactly one skill per command.
// A CLI edits those files through its link, so one that is not what swrm wrote
// is left while there is nothing new to write, and backed up before a rewrite.
func (l Layout) syncCommandSkills(items []srcItem, frozen map[string]bool, lock *Lock, label string, opts SyncOptions, rep *SyncReport) (err error) {
	f := l.renderFormat()
	base := lock.Baseline(renderCLI, renderKind, f.dir)
	next, pending := maps.Clone(base), map[string]LockItem{}
	if next == nil {
		next = map[string]LockItem{}
	}
	want := map[string]string{}
	for _, it := range items {
		want[it.Name] = commandSkill(it)
		p := LockItem{Fingerprint: HashPayload(want[it.Name])}
		if it.Plugin == "" {
			p.Source = HashPayload(it.Content)
		}
		pending[it.Name] = p
	}
	f.beforeWrite = sync.OnceValue(func() error {
		lock.SetBaseline(renderCLI, pendingKind(renderKind), f.dir, pending)
		return lock.Save(l.LockPath())
	})
	if !opts.DryRun {
		defer func() {
			lock.SetBaseline(renderCLI, pendingKind(renderKind), f.dir, nil)
			lock.SetBaseline(renderCLI, renderKind, f.dir, next)
		}()
	}
	for _, it := range items {
		name, path, content := it.Name, f.path(it.Name), want[it.Name]
		cur, readErr := os.ReadFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			return readErr
		}
		there := readErr == nil
		if there && string(cur) == content {
			next[name] = pending[name]
			continue
		}
		b, has := base[name]
		edited := there && has && HashPayload(string(cur)) != b.Fingerprint
		if edited && !opts.Reconcile && b.Fingerprint == pending[name].Fingerprint {
			if !rep.itemConflicts[path] {
				rep.Notes = append(rep.Notes, handEditedNote(label, "command", name, path))
			}
			continue
		}
		line := fmt.Sprintf("%-12s %-11s %-24s updated", label, "command", name)
		where := "a backup is made first"
		if !opts.DryRun {
			if edited || (there && !has) {
				dest, err := backup(l.BackupsDir(), filepath.Dir(path))
				if err != nil {
					return err
				}
				where = "backup at " + dest
				if !has {
					line += " (backup " + dest + ")" // no sync recorded what it held
				}
			}
			if err := f.write(name, content); err != nil {
				return err
			}
			next[name] = pending[name]
		}
		if there {
			rep.Lines = append(rep.Lines, line)
		}
		if edited {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%-12s %-11s %-24s edited by hand in %s — overwritten with the store's version, %s", label, "command", name, path, where))
		}
	}
	if opts.DryRun {
		return nil
	}
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return nil
	}
	maps.DeleteFunc(next, func(name string, _ LockItem) bool { _, wanted := want[name]; return !wanted && !frozen[name] })
	var errs []error
	for _, e := range entries {
		name, dir := e.Name(), filepath.Join(f.dir, e.Name())
		if _, wanted := want[name]; wanted || frozen[name] {
			continue
		}
		data, readErr := os.ReadFile(f.path(name))
		if b, has := base[name]; readErr == nil && has && HashPayload(string(data)) != b.Fingerprint {
			if _, err := backup(l.BackupsDir(), dir); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		errs = append(errs, os.RemoveAll(dir))
	}
	return errors.Join(errs...)
}

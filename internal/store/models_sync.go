// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/maxpill/swrm/internal/adapter"
)

// modelSync is one pass over the "models" kind. A target is written before its
// other settings are, and read back after a profile was filled from the default
// home, so one pass settles both.
type modelSync struct {
	l      Layout
	lock   *Lock
	opts   SyncOptions
	rep    *SyncReport
	models Models                  // models.toml as this pass leaves it
	at     map[string]*modelTarget // by label
}

type modelTarget struct {
	id, label string
	spec      adapter.ModelSpec
	file      ModelDef // what the CLI's file holds, or would after a dry run
	want      ModelDef
	base      ModelDef
}

// mergeField settles one field from the CLI's value, the store's and the one
// both held after the last sync. store and cli are what each is to hold.
func mergeField(cli, inStore, base string, oneWay bool) (store, want string, conflict bool) {
	switch {
	case cli == inStore:
		return cli, cli, false
	case !oneWay && inStore == base:
		return cli, cli, false
	case oneWay && inStore == "" && base == "":
		return "", cli, false // never swrm's
	}
	return inStore, inStore, !oneWay && cli != base
}

// pullModels reads every target's model, brings what changed in a CLI into
// models.toml and plans what push writes. The first pass only records.
func (l Layout) pullModels(installed []adapter.Installed, lock *Lock, hold held, opts SyncOptions, rep *SyncReport) *modelSync {
	s := &modelSync{l: l, lock: lock, opts: opts, rep: rep, at: map[string]*modelTarget{}}
	if hold["models"] {
		return s
	}
	stored, err := l.LoadModels(registryFromOptions(opts))
	if err != nil {
		rep.Errs = append(rep.Errs, err)
		return s
	}
	s.models = maps.Clone(stored)
	labels, paths := map[string]bool{}, map[string]string{}
	for _, in := range installed {
		labels[targetLabel(in.Adapter)] = true
	}
	var lines, notes []string
	for _, in := range installed {
		t := &modelTarget{id: in.Adapter.Info().ID, label: targetLabel(in.Adapter), spec: in.Adapter.ConfigTargets().Models}
		if t.spec.Path == "" {
			continue
		}
		if other := sharedWith(paths, t.spec.Path); other != "" {
			notes = append(notes, fmt.Sprintf("%-12s model       uses %s's file %s, so it follows that one", t.label, other, t.spec.Path))
			continue
		}
		paths[t.label] = t.spec.Path
		f, err := readModelFile(t.spec)
		if errors.Is(err, ErrModelShape) {
			notes = append(notes, fmt.Sprintf("%-12s model       %v", t.label, err))
			continue
		} else if err != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("%s model: %w", t.label, err))
			continue
		}
		var renamed string
		if t.base, renamed = s.baseline(t, labels); renamed != "" {
			lines = append(lines, fmt.Sprintf("%-12s model       %s ← %s (renamed)", "store", t.label, renamed))
		}
		t.file = f.def
		cli, inStore := f.def, s.models[t.label]
		if f.empty {
			cli = t.base
		}
		var next ModelDef
		var clash [2]bool
		next.Model, t.want.Model, clash[0] = mergeField(cli.Model, inStore.Model, t.base.Model, opts.OneWay)
		next.Effort, t.want.Effort, clash[1] = mergeField(cli.Effort, inStore.Effort, t.base.Effort, opts.OneWay)
		if clash[0] || clash[1] {
			notes = append(notes, fmt.Sprintf("%-12s model       changed both in the store (%s) and in the CLI (%s) — the store's is kept", t.label, inStore, cli))
		}
		if next != inStore {
			lines = append(lines, fmt.Sprintf("%-12s model       %s ← %s (%s)", "store", t.label, t.spec.Path, next))
		}
		s.models.set(t.label, next)
		if over := overriddenEffort(t.spec, f.doc, t.want); over != "" {
			notes = append(notes, fmt.Sprintf("%-12s model       %s in %s sets %s, which beats effort %s", t.label, t.spec.PerModelKey, t.spec.Path, over, t.want.Effort))
		}
		s.at[t.label] = t
	}
	if !s.save(stored) {
		s.at = map[string]*modelTarget{}
		return s
	}
	rep.Lines, rep.Notes = append(rep.Lines, lines...), append(rep.Notes, notes...)
	// Saved before any CLI is written: a sync killed later must not read what
	// was just pulled as a change of the store.
	for _, t := range s.at {
		next := s.models[t.label]
		if t.file.Model == next.Model {
			t.base.Model = next.Model
		}
		if t.file.Effort == next.Effort {
			t.base.Effort = next.Effort
		}
		s.record(t)
	}
	if !opts.DryRun {
		if err := lock.Save(l.LockPath()); err != nil {
			rep.Errs = append(rep.Errs, err)
		}
	}
	return s
}

func sharedWith(paths map[string]string, path string) string {
	for _, label := range slices.Sorted(maps.Keys(paths)) {
		if SameFile(paths[label], path) {
			return label
		}
	}
	return ""
}

// save writes models.toml when it no longer holds what stored does.
func (s *modelSync) save(stored Models) bool {
	if maps.Equal(stored, s.models) {
		return true
	}
	if s.opts.DryRun {
		before, _ := stored.encode()
		after, _ := s.models.encode()
		s.rep.addDiff("store", "models", dryRunDiff(s.l.ModelsFile(), before, after))
		return true
	}
	if err := s.models.save(s.l); err != nil {
		s.rep.Errs = append(s.rep.Errs, fmt.Errorf("models: %w", err))
		return false
	}
	return true
}

// baseline is what t held after the last sync. A home synced under another name
// is a renamed profile: its entry moves along, and with none to move it is new.
func (s *modelSync) baseline(t *modelTarget, labels map[string]bool) (base ModelDef, renamed string) {
	items := s.lock.Baseline(t.id, "models", t.spec.Path)
	base = ModelDef{Model: items["model"].Fingerprint, Effort: items["effort"].Fingerprint}
	old := items["model"].Source
	if old == "" {
		old = items["effort"].Source
	}
	if old == "" || old == t.label {
		return base, ""
	}
	entry, had := s.models[old]
	if _, taken := s.models[t.label]; !had || taken || labels[old] {
		return ModelDef{}, ""
	}
	delete(s.models, old)
	s.models[t.label] = entry
	return base, old
}

func (s *modelSync) record(t *modelTarget) {
	if s.opts.DryRun {
		return
	}
	items := map[string]LockItem{}
	if t.base.Model != "" {
		items["model"] = LockItem{Fingerprint: t.base.Model, Source: t.label}
	}
	if t.base.Effort != "" {
		items["effort"] = LockItem{Fingerprint: t.base.Effort, Source: t.label}
	}
	s.lock.SetBaseline(t.id, "models", t.spec.Path, items)
}

// push writes a target's planned model into its file.
func (s *modelSync) push(a adapter.Adapter) {
	t := s.at[targetLabel(a)]
	if t == nil || t.file == t.want {
		return
	}
	if s.opts.DryRun {
		s.rep.addDiff(t.label, "models", dryRunDiff(t.spec.Path, modelText(t.spec, t.file), modelText(t.spec, t.want)))
	} else if err := s.l.writeModelFile(t.spec, t.file, t.want); err != nil {
		s.rep.fail(fmt.Errorf("%s model: %w", t.label, err))
		delete(s.at, t.label)
		return
	}
	s.rep.Lines = append(s.rep.Lines, fmt.Sprintf("%-12s model       → %s (%s)", t.label, t.spec.Path, t.want))
	t.file, t.base = t.want, s.models[t.label]
	s.record(t)
}

// modelText shows only the two settings, so a diff never holds the file's secrets.
func modelText(spec adapter.ModelSpec, def ModelDef) string {
	out := ""
	for _, f := range modelFields(spec, &def) {
		if *f.value != "" {
			out += fmt.Sprintf("%s: %q\n", f.key, *f.value)
		}
	}
	return out
}

// planned puts into doc, read from path, what a dry run did not write there.
func (s *modelSync) planned(path string, doc map[string]any) {
	for _, t := range s.at {
		if s.opts.DryRun && t.spec.Path == path {
			applyModel(t.spec, doc, t.file)
		}
	}
}

// inherited records what a profile's settings just got from the default home's.
func (s *modelSync) inherited(a adapter.Adapter, added map[string]any) {
	t := s.at[targetLabel(a)]
	if t == nil || s.opts.OneWay {
		return
	}
	got, err := modelIn(t.spec, added)
	if err != nil || got == (ModelDef{}) {
		return
	}
	next := t.file
	if got.Model != "" {
		next.Model = got.Model
	}
	if got.Effort != "" {
		next.Effort = got.Effort
	}
	stored := maps.Clone(s.models)
	s.models.set(t.label, next)
	if !s.save(stored) {
		s.models = stored
		return
	}
	s.rep.Lines = append(s.rep.Lines, fmt.Sprintf("%-12s model       %s ← %s (%s)", "store", t.label, t.spec.Path, next))
	t.file, t.want, t.base = next, next, next
	s.record(t)
}

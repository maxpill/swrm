// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
)

// ModelDef is the default model and effort of one sync target's main session.
// An empty field is not set.
type ModelDef struct {
	Model  string `toml:"model,omitempty"`
	Effort string `toml:"effort,omitempty"`
}

func (d ModelDef) String() string {
	switch {
	case d == ModelDef{}:
		return "not set"
	case d.Effort == "":
		return d.Model
	case d.Model == "":
		return "effort " + d.Effort
	}
	return d.Model + ", effort " + d.Effort
}

// Models is models.toml: one table per sync target, "claude" or "claude@work".
type Models map[string]ModelDef

// ParseModels refuses what a save would drop or a sync could not carry: an
// unknown key, a target no CLI has, an effort for a CLI without one.
func ParseModels(data []byte, clis []adapter.Adapter) (Models, error) {
	m := Models{}
	md, err := toml.Decode(string(data), &m)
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
	for _, target := range slices.Sorted(maps.Keys(m)) {
		if err := CheckModel(target, m[target], clis); err != nil {
			return nil, err
		}
		for key, v := range map[string]string{"model": m[target].Model, "effort": m[target].Effort} {
			if v == "" && md.IsDefined(target, key) {
				return nil, fmt.Errorf("%s: %s is empty; leave the key out", target, key)
			}
		}
	}
	return m, nil
}

// CheckModel says why def cannot be kept for target.
func CheckModel(target string, def ModelDef, clis []adapter.Adapter) error {
	cli, name, profile := strings.Cut(target, "@")
	i := slices.IndexFunc(clis, func(a adapter.Adapter) bool { return a.Info().ID == cli })
	if i < 0 || strings.TrimSpace(name) != name || profile && name == "" {
		return fmt.Errorf("%q is not a CLI or <cli>@<profile>", target)
	}
	if name == "standard" {
		return fmt.Errorf("%s: the default home is written as plain %s", target, cli)
	}
	spec := clis[i].ConfigTargets().Models
	if spec.Path == "" {
		return fmt.Errorf("%s has no model setting swrm can write", cli)
	}
	if _, scoped := clis[i].(adapter.HomeScoped); profile && !scoped {
		return fmt.Errorf("%s: swrm does not sync the config of %s profiles", target, cli)
	}
	if def.Effort != "" && spec.EffortKey == "" {
		return fmt.Errorf("%s has no separate effort setting; choose a model whose name says it", cli)
	}
	if !plainValue(def.Model) || !plainValue(def.Effort) {
		return fmt.Errorf("%s: a model or effort cannot hold control characters or surrounding blanks", target)
	}
	return nil
}

func plainValue(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

// LoadModels reads models.toml; a missing file holds nothing.
func (l Layout) LoadModels(clis []adapter.Adapter) (Models, error) {
	data, err := os.ReadFile(l.ModelsFile())
	if os.IsNotExist(err) {
		return Models{}, nil
	} else if err != nil {
		return nil, err
	}
	m, err := ParseModels(data, clis)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", l.ModelsFile(), err)
	}
	return m, nil
}

func (m Models) encode() (string, error) {
	var b strings.Builder
	err := toml.NewEncoder(&b).Encode(m)
	return b.String(), err
}

func (m Models) save(l Layout) error {
	data, err := m.encode()
	if err != nil {
		return err
	}
	if _, err := backup(l.BackupsDir(), l.ModelsFile()); err != nil {
		return err
	}
	return writeFileAtomic(l.ModelsFile(), []byte(data), 0o644)
}

// set stores def for target, or drops the table when nothing is left in it.
func (m Models) set(target string, def ModelDef) {
	if def == (ModelDef{}) {
		delete(m, target)
		return
	}
	m[target] = def
}

// EditModels loads, changes and saves models.toml under the sync lock.
func (l Layout) EditModels(ctx context.Context, clis []adapter.Adapter, fn func(Models) error) error {
	return l.Locked(ctx, func() error {
		if err := l.sourceGone("models"); err != nil {
			return err
		}
		m, err := l.LoadModels(clis)
		if err != nil {
			return err
		}
		before := maps.Clone(m)
		if err := fn(m); err != nil {
			return err
		}
		if maps.Equal(before, m) {
			return nil
		}
		return m.save(l)
	})
}

// ModelRow is one target's model for a listing: what the store holds and what
// the CLI's own file holds.
type ModelRow struct {
	Target string
	Path   string // empty for a store entry no target here has
	Store  ModelDef
	CLI    ModelDef
	Err    error // the CLI's file could not be read
}

// Value is the store's setting, or the CLI's own where the store has none.
func (r ModelRow) Value() ModelDef {
	if r.Store != (ModelDef{}) {
		return r.Store
	}
	return r.CLI
}

// ModelRowFor is target's row, with spec from the adapter rooted at its home.
func ModelRowFor(target string, spec adapter.ModelSpec, m Models) ModelRow {
	f, err := readModelFile(spec)
	return ModelRow{Target: target, Path: spec.Path, Store: m[target], CLI: f.def, Err: err}
}

// ModelRows lists every target of clis and homes, then the store's entries for
// targets that are not here.
func (l Layout) ModelRows(clis, all []adapter.Adapter, homes []ProfileHome) ([]ModelRow, error) {
	m, err := l.LoadModels(all)
	if err != nil {
		return nil, err
	}
	installed := make([]adapter.Installed, len(clis))
	for i, a := range clis {
		installed[i] = adapter.Installed{Adapter: a}
	}
	var rep SyncReport
	targets, _ := withProfileHomes(installed, SyncOptions{Homes: func() ([]ProfileHome, error) { return homes, nil }}, &rep)
	slices.SortStableFunc(targets, func(a, b adapter.Installed) int {
		return slices.IndexFunc(clis, sameCLI(a.Adapter)) - slices.IndexFunc(clis, sameCLI(b.Adapter))
	})
	var out []ModelRow
	for _, in := range targets {
		spec, label := in.Adapter.ConfigTargets().Models, targetLabel(in.Adapter)
		if spec.Path == "" {
			continue
		}
		out = append(out, ModelRowFor(label, spec, m))
		delete(m, label)
	}
	for _, target := range slices.Sorted(maps.Keys(m)) {
		out = append(out, ModelRow{Target: target, Store: m[target]})
	}
	return out, nil
}

func sameCLI(a adapter.Adapter) func(adapter.Adapter) bool {
	return func(b adapter.Adapter) bool { return a.Info().ID == b.Info().ID }
}

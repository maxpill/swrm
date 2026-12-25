// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
)

// ErrModelShape marks a model setting that is not a plain string: the user's own.
var ErrModelShape = errors.New("swrm can't model it, so it is left as yours")

// modelFile is a CLI's config file as far as its model setting goes.
type modelFile struct {
	raw   string
	doc   map[string]any
	empty bool // gone or blank: a reset, not a deletion
	def   ModelDef
}

func readModelFile(spec adapter.ModelSpec) (modelFile, error) {
	data, err := os.ReadFile(spec.Path)
	if err != nil && !os.IsNotExist(err) {
		return modelFile{}, err
	}
	f := modelFile{raw: string(data), doc: map[string]any{}, empty: strings.TrimSpace(string(data)) == ""}
	if spec.Format == adapter.ModelTOML {
		err = toml.Unmarshal(data, &f.doc)
	} else {
		err = decodeJSON(data, &f.doc)
	}
	if err != nil {
		return modelFile{}, fmt.Errorf("parse %s: %w", spec.Path, err)
	}
	f.def, err = modelIn(spec, f.doc)
	return f, err
}

func modelIn(spec adapter.ModelSpec, doc map[string]any) (ModelDef, error) {
	var def ModelDef
	for _, field := range modelFields(spec, &def) {
		v, ok := doc[field.key]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if !ok || !plainValue(s) {
			return ModelDef{}, fmt.Errorf("%s in %s: %w", field.key, spec.Path, ErrModelShape)
		}
		*field.value = s
	}
	return def, nil
}

type modelField struct {
	key   string
	value *string
}

// modelFields pairs the vendor's keys with def's fields.
func modelFields(spec adapter.ModelSpec, def *ModelDef) []modelField {
	out := []modelField{{spec.ModelKey, &def.Model}}
	if spec.EffortKey != "" {
		out = append(out, modelField{spec.EffortKey, &def.Effort})
	}
	return out
}

// applyModel puts def into a decoded document, removing what def leaves out.
func applyModel(spec adapter.ModelSpec, doc map[string]any, def ModelDef) {
	for _, f := range modelFields(spec, &def) {
		if *f.value == "" {
			delete(doc, f.key)
		} else {
			doc[f.key] = *f.value
		}
	}
}

// writeModelFile replaces from with to in the CLI's file. A file that no longer
// holds from was changed by the CLI meanwhile and is left alone.
func (l Layout) writeModelFile(spec adapter.ModelSpec, from, to ModelDef) error {
	return retryVendor(func() error {
		f, err := readModelFile(spec)
		if err != nil {
			return err
		}
		if f.def != from {
			return fmt.Errorf("%s %w", spec.Path, ErrFileChanged)
		}
		var data []byte
		if spec.Format == adapter.ModelTOML {
			text := f.raw
			for _, field := range modelFields(spec, &to) {
				if text, err = setTopLevelTOML(text, field.key, *field.value); err != nil {
					return fmt.Errorf("%s: %w", spec.Path, err)
				}
			}
			data = []byte(text)
		} else {
			applyModel(spec, f.doc, to)
			if data, err = encodeJSONLike([]byte(f.raw), f.doc); err != nil {
				return fmt.Errorf("%s: %w", spec.Path, err)
			}
		}
		if f.raw != "" {
			if _, err := backup(l.BackupsDir(), spec.Path); err != nil {
				return err
			}
		}
		return writeVendorFile(spec.Path, f.raw, data, 0o600)
	})
}

// overriddenEffort names a per-model setting that beats def's effort, or "".
func overriddenEffort(spec adapter.ModelSpec, doc map[string]any, def ModelDef) string {
	table, _ := doc[spec.PerModelKey].(map[string]any)
	if def.Model == "" || def.Effort == "" {
		return ""
	}
	alias, _, _ := strings.Cut(def.Model, "[") // opus[1m]
	var out []string
	for _, name := range slices.Sorted(maps.Keys(table)) {
		entry, _ := table[name].(map[string]any)
		effort, _ := entry[spec.EffortKey].(string)
		if effort == "" || effort == def.Effort {
			continue
		}
		if name == def.Model || name == alias || slices.Contains(strings.Split(name, "-"), alias) {
			out = append(out, fmt.Sprintf("%s = %s for %s", spec.EffortKey, effort, name))
		}
	}
	return strings.Join(out, ", ")
}

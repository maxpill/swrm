// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package variant manages execution profiles (variants) for vendor CLIs.
//
// A Variant unifies provider presets (custom environment variables such as
// ANTHROPIC_BASE_URL and API tokens) and account profiles (isolated config homes
// and keychain credentials). Every registered CLI has an immutable "standard"
// variant: the CLI's own login. Users see variants as profiles.
package variant

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
)

// SupportedCLIs have built-in standard blueprints and variant support.
var SupportedCLIs = []string{"claude", "codex", "opencode", "antigravity", "cursor"}

// Variant is one execution profile for a CLI.
type Variant struct {
	CLI         string   `toml:"cli" json:"cli"`
	Name        string   `toml:"name" json:"name"`
	Description string   `toml:"description,omitempty" json:"description,omitempty"`
	Env         []string `toml:"env,omitempty" json:"env,omitempty"`
	Home        string   `toml:"home,omitempty" json:"home,omitempty"`
	TokenRef    string   `toml:"token_ref,omitempty" json:"token_ref,omitempty"`
	Default     bool     `toml:"default,omitempty" json:"default,omitempty"`
	Failover    []string `toml:"failover,omitempty" json:"failover,omitempty"`
	// IsStandard marks built-in standard blueprints (read-only baselines).
	IsStandard bool `toml:"-" json:"is_standard,omitempty"`
}

// Store holds the persistent list of custom variants and project bindings.
type Store struct {
	Variants []Variant                    `toml:"variant"`
	Projects map[string]map[string]string `toml:"projects,omitempty"`

	// legacy lists the legacy files Load folded in; update persists and renames them.
	legacy []string
}

func StorePath() string { return filepath.Join(config.Home(), "variants.toml") }

const standardDescription = "the CLI's own login"

// StandardBlueprint returns the immutable standard blueprint for a CLI.
func StandardBlueprint(cli string) Variant {
	return Variant{
		CLI:         cli,
		Name:        "standard",
		Description: standardDescription,
		IsStandard:  true,
	}
}

// Load reads variants.toml and folds in any legacy accounts.toml or
// presets.toml in memory only. The next locked update persists them and
// renames each legacy file to *.migrated, so a later delete sticks.
func Load() (*Store, error) {
	s := &Store{Projects: map[string]map[string]string{}}
	data, err := os.ReadFile(StorePath())
	switch {
	case err == nil:
		if err := decodeStrict(data, s); err != nil {
			return nil, fmt.Errorf("parse %s: %w", StorePath(), err)
		}
	case !os.IsNotExist(err):
		return nil, err
	}
	if s.Projects == nil {
		s.Projects = map[string]map[string]string{}
	}
	if err := s.foldLegacy(); err != nil {
		return nil, err
	}
	for i := range s.Variants {
		v := &s.Variants[i]
		// A relative home would resolve against whichever folder swrm runs in.
		if h, err := expandHome(v.Home); err != nil {
			return nil, err
		} else if h != "" && !filepath.IsAbs(h) {
			return nil, fmt.Errorf("profile %s@%s: home %q must be an absolute path or start with ~/", v.CLI, v.Name, v.Home)
		}
		home, err := normalizeHome(v.Home)
		if err != nil {
			return nil, err
		}
		v.Home = home
	}
	return s, nil
}

// decodeStrict refuses a key the store does not know: a misspelled home or
// token_ref would otherwise launch the default login under the account's name.
func decodeStrict(data []byte, s *Store) error {
	md, err := toml.Decode(string(data), s)
	if err != nil {
		return err
	}
	if un := md.Undecoded(); len(un) > 0 {
		keys := make([]string, len(un))
		for i, k := range un {
			keys[i] = k.String()
		}
		return fmt.Errorf("unknown key %s", strings.Join(keys, ", "))
	}
	return nil
}

// Locked runs fn under the variants.toml lock, for writers that bypass update.
func Locked(fn func() error) error {
	release, err := filelock.Acquire(context.Background(), StorePath()+".lock")
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

func (s *Store) Save() error {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(s); err != nil {
		return err
	}
	if err := os.MkdirAll(config.Home(), 0o755); err != nil {
		return err
	}
	return config.WriteFileAtomic(StorePath(), []byte(b.String()), 0o600)
}

// AllWithStandards returns all standard blueprints followed by all custom variants.
func (s *Store) AllWithStandards() []Variant {
	var out []Variant
	for _, cli := range SupportedCLIs {
		out = append(out, s.ForCLI(cli)...)
	}
	return out
}

// ForCLI returns the standard blueprint for cli plus all custom variants for cli.
func (s *Store) ForCLI(cli string) []Variant {
	custom := make([]Variant, 0, len(s.Variants))
	hasDefault := false
	for _, v := range s.Variants {
		if v.CLI == cli {
			if v.Default {
				hasDefault = true
			}
			custom = append(custom, v)
		}
	}
	sort.Slice(custom, func(i, j int) bool { return custom[i].Name < custom[j].Name })

	std := StandardBlueprint(cli)
	if !hasDefault {
		std.Default = true
	}
	return append([]Variant{std}, custom...)
}

func (s *Store) Find(cli, name string) (*Variant, bool) {
	if name == "standard" || name == "" {
		std := StandardBlueprint(cli)
		hasCustomDefault := false
		for _, v := range s.Variants {
			if v.CLI == cli && v.Default {
				hasCustomDefault = true
				break
			}
		}
		std.Default = !hasCustomDefault
		return &std, true
	}
	for i := range s.Variants {
		if s.Variants[i].CLI == cli && s.Variants[i].Name == name {
			return &s.Variants[i], true
		}
	}
	return nil, false
}

// FindAny searches across all CLIs for a variant named name; a name that
// several CLIs use is an error rather than a guess.
func (s *Store) FindAny(name string) (*Variant, bool, error) {
	var found *Variant
	var matches []string
	for i := range s.Variants {
		if s.Variants[i].Name == name {
			found = &s.Variants[i]
			matches = append(matches, s.Variants[i].CLI+"@"+name)
		}
	}
	if len(matches) > 1 {
		return nil, false, fmt.Errorf("%q is ambiguous: %s — name the CLI", name, strings.Join(matches, ", "))
	}
	if found != nil {
		return found, true, nil
	}
	for _, cli := range SupportedCLIs {
		if name == cli || name == cli+"-standard" {
			std := StandardBlueprint(cli)
			return &std, true, nil
		}
	}
	return nil, false, nil
}

// Resolve picks the variant for a CLI in a working directory:
// explicit name > project binding > default variant > standard blueprint.
func (s *Store) Resolve(cli, explicit, cwd string) (*Variant, error) {
	if explicit != "" {
		v, ok := s.Find(cli, explicit)
		if !ok {
			return nil, fmt.Errorf("no profile %s@%s — `swrm profile list`", cli, explicit)
		}
		return v, nil
	}
	if name := s.Bound(cli, cwd); name != "" {
		v, ok := s.Find(cli, name)
		if !ok {
			return nil, fmt.Errorf("project binding points at %s@%s, which no longer exists — `swrm profile list`", cli, name)
		}
		return v, nil
	}
	for i := range s.Variants {
		if s.Variants[i].CLI == cli && s.Variants[i].Default {
			return &s.Variants[i], nil
		}
	}
	std := StandardBlueprint(cli)
	std.Default = true
	return &std, nil
}

// Bound names the variant cwd, or the nearest bound folder above it, is bound
// to for cli; "" when none is. It resolves symlinks on disk.
func (s *Store) Bound(cli, cwd string) string {
	if cwd == "" {
		return ""
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	best, bestDir, bestLen := "", "", 0
	cwdKey := config.RealPathKey(abs)
	for dir, byCLI := range s.Projects {
		name, ok := byCLI[cli]
		if !ok {
			continue
		}
		key := config.RealPathKey(dir)
		rel, err := filepath.Rel(key, cwdKey)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(key) > bestLen || (len(key) == bestLen && dir < bestDir) {
			best, bestDir, bestLen = name, dir, len(key)
		}
	}
	return best
}

// ParseTarget splits "claude@minimax" into ("claude", "minimax").
func ParseTarget(arg string) (cli, variantName string) {
	cli, variantName, _ = strings.Cut(arg, "@")
	return cli, variantName
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/store"
)

// bind stores abs for cli; key is config.RealPathKey(abs), resolved by the
// caller before the lock.
func (s *Store) bind(abs, key, cli, name string) error {
	if name == "" {
		name = "standard" // what Find already reads "" as; a stored "" binds nothing
	}
	if _, ok := s.Find(cli, name); !ok {
		return fmt.Errorf("no profile %s@%s", cli, name)
	}
	for d, byCLI := range s.Projects {
		if _, ok := byCLI[cli]; ok && d != abs && config.RealPathKey(d) == key {
			delete(byCLI, cli)
			if len(byCLI) == 0 {
				delete(s.Projects, d)
			}
		}
	}
	if s.Projects[abs] == nil {
		s.Projects[abs] = map[string]string{}
	}
	s.Projects[abs][cli] = name
	return nil
}

func (s *Store) add(v Variant) (*Variant, error) {
	if !slices.Contains(SupportedCLIs, v.CLI) {
		return nil, fmt.Errorf("profiles are not supported for %q", v.CLI)
	}
	if err := ValidateName(v.Name); err != nil {
		return nil, err
	}
	if _, exists := s.Find(v.CLI, v.Name); exists {
		return nil, fmt.Errorf("profile %s@%s already exists", v.CLI, v.Name)
	}
	if err := validateEnv(v.Env); err != nil {
		return nil, fmt.Errorf("profile %s@%s: %w", v.CLI, v.Name, err)
	}
	if v.Home == "" && len(v.Env) == 0 && v.TokenRef == "" {
		v.Home = DefaultHome(v.CLI, v.Name)
	}
	home, err := normalizeHome(v.Home)
	if err != nil {
		return nil, err
	}
	v.Home = home
	if err := s.sharedHome(v); err != nil {
		return nil, err
	}
	if v.Home != "" {
		if err := os.MkdirAll(v.Home, 0o700); err != nil {
			return nil, err
		}
		if v.CLI == "claude" {
			_ = SeedClaudeProfileSettings(v.Home)
		}
	}
	s.Variants = append(s.Variants, v)
	return &s.Variants[len(s.Variants)-1], nil
}

func (s *Store) edit(cli, name string, updated Variant) error {
	if name == "standard" {
		return fmt.Errorf("standard is %s's own login and cannot be edited", cli)
	}
	if err := validateEnv(updated.Env); err != nil {
		return fmt.Errorf("profile %s@%s: %w", cli, name, err)
	}
	home, err := normalizeHome(updated.Home)
	if err != nil {
		return err
	}
	updated.Home = home
	for i := range s.Variants {
		if s.Variants[i].CLI == cli && s.Variants[i].Name == name {
			changed := home != s.Variants[i].Home || !slices.Equal(updated.Env, s.Variants[i].Env)
			if changed && home == "" && len(updated.Env) == 0 && s.Variants[i].TokenRef == "" {
				return fmt.Errorf("profile %s@%s needs at least one of a home, env or a token", cli, name)
			}
			if changed {
				if err := s.sharedHome(Variant{CLI: cli, Name: name, Home: home, Env: updated.Env}); err != nil {
					return err
				}
			}
			if home != "" {
				if err := os.MkdirAll(home, 0o700); err != nil {
					return err
				}
				if cli == "claude" {
					_ = SeedClaudeProfileSettings(home)
				}
			}
			// Only the edited fields: updated was read before the lock, and
			// its token, default and failover may be stale by now.
			s.Variants[i].Description = updated.Description
			s.Variants[i].Env = updated.Env
			s.Variants[i].Home = updated.Home
			return nil
		}
	}
	return fmt.Errorf("no profile %s@%s", cli, name)
}

// DefaultHome returns the canonical isolated home path for a home-scoped CLI,
// or "" when the CLI has no config-home isolation mechanism.
func DefaultHome(cli, name string) string {
	switch cli {
	case "claude", "codex", "opencode", "antigravity":
		return filepath.Join(config.Home(), "accounts", cli, name)
	default:
		return ""
	}
}

// SeedClaudeProfileSettings fills a Claude profile home's settings.json with
// the shareable keys it lacks from the primary home's, the one sync keeps
// profiles at parity with.
func SeedClaudeProfileSettings(profileHome string) error {
	if profileHome == "" {
		return nil
	}
	h, err := config.UserHome()
	if err != nil || h == "" {
		return nil
	}
	primary, _ := adapter.EnvHome(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(h, ".claude"), ProfileHomes("claude")...)
	if filepath.Clean(primary) == filepath.Clean(profileHome) {
		return nil
	}
	_, err = store.ClaudeSettingsParity(filepath.Join(primary, "settings.json"), filepath.Join(profileHome, "settings.json"))
	return err
}

// Copy duplicates a source variant or blueprint into a new variant.
func (s *Store) Copy(cli, sourceName, newName string, v Variant) (*Variant, error) {
	if newName == "" || newName == "standard" {
		return nil, fmt.Errorf("invalid profile name %q", newName)
	}
	if v.IsStandard && v.Description == standardDescription {
		v.Description = ""
	}
	v.CLI = cli
	v.Name = newName
	v.IsStandard = false
	v.Default = false
	// Never share a source variant's isolated home directory across two names.
	if v.Home != "" {
		v.Home = DefaultHome(cli, newName)
		if v.Home == "" {
			v.Home = filepath.Join(config.Home(), "accounts", cli, newName)
		}
	}
	// The keychain item is keyed by variant name, so the source's token
	// reference can never resolve under the new one.
	v.TokenRef = ""
	return s.Add(v)
}

func (s *Store) remove(cli, name string) error {
	if name == "standard" {
		return fmt.Errorf("standard is %s's own login and cannot be removed", cli)
	}
	for i := range s.Variants {
		if s.Variants[i].CLI == cli && s.Variants[i].Name == name {
			s.Variants = append(s.Variants[:i], s.Variants[i+1:]...)
			s.pruneReferences(cli, name)
			return nil
		}
	}
	return fmt.Errorf("no profile %s@%s", cli, name)
}

// pruneReferences drops project bindings and failover entries that name a
// removed variant, so nothing later falls back to a different account silently.
func (s *Store) pruneReferences(cli, name string) {
	for dir, byCLI := range s.Projects {
		if byCLI[cli] == name {
			delete(byCLI, cli)
		}
		if len(byCLI) == 0 {
			delete(s.Projects, dir)
		}
	}
	for i := range s.Variants {
		if s.Variants[i].CLI == cli {
			s.Variants[i].Failover = slices.DeleteFunc(s.Variants[i].Failover, func(n string) bool { return n == name })
		}
	}
}

func (s *Store) setDefault(cli, name string) error {
	if !slices.Contains(SupportedCLIs, cli) {
		return fmt.Errorf("profiles are not supported for %q", cli)
	}
	if _, ok := s.Find(cli, name); !ok {
		return fmt.Errorf("no profile %s@%s", cli, name)
	}
	for i := range s.Variants {
		if s.Variants[i].CLI == cli {
			s.Variants[i].Default = (name != "standard" && s.Variants[i].Name == name)
		}
	}
	return nil
}

// update runs fn against a freshly loaded store under a cross-process lock
// and saves the result, so concurrent mutators cannot overwrite each other.
func update(fn func(*Store) error) (*Store, error) {
	release, err := filelock.Acquire(context.Background(), StorePath()+".lock")
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := Load()
	if err != nil {
		return nil, err
	}
	if err := fn(f); err != nil {
		return nil, err
	}
	if err := f.Save(); err != nil {
		return nil, err
	}
	for _, p := range f.legacy {
		if err := os.Rename(p, p+".migrated"); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	f.legacy = nil
	return f, nil
}

// apply runs fn on a fresh store under the lock, then adopts the saved
// result into s so the caller sees what was written.
func (s *Store) apply(fn func(*Store) error) error {
	f, err := update(fn)
	if err != nil {
		return err
	}
	*s = *f
	return nil
}

func (s *Store) Bind(dir, cli, name string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	key := config.RealPathKey(abs)
	return s.apply(func(f *Store) error { return f.bind(abs, key, cli, name) })
}

// Add registers a new custom variant.
func (s *Store) Add(v Variant) (*Variant, error) {
	err := s.apply(func(f *Store) error {
		_, err := f.add(v)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &s.Variants[len(s.Variants)-1], nil
}

// Edit updates an existing custom variant.
func (s *Store) Edit(cli, name string, updated Variant) error {
	return s.apply(func(f *Store) error { return f.edit(cli, name, updated) })
}

// Remove deletes a custom variant.
func (s *Store) Remove(cli, name string) error {
	return s.apply(func(f *Store) error {
		// Credentials first, as in Switch: ~/.gemini must not keep a removed login.
		if v, ok := f.Find(cli, name); ok && cli == "antigravity" && v.Default && !v.IsStandard {
			if err := RestoreAntigravityGlobal(); err != nil {
				return err
			}
		}
		return f.remove(cli, name)
	})
}

// SetDefault sets the default variant for a CLI. If name is "standard", clears default from all custom variants.
func (s *Store) SetDefault(cli, name string) error {
	return s.apply(func(f *Store) error { return f.setDefault(cli, name) })
}

// Switch sets default and performs any active credential synchronization.
// The credentials move first: a default saved ahead of a failed copy would
// name one account while ~/.gemini holds another. Both run under the lock,
// against the variant as it is on disk.
func (s *Store) Switch(cli, name string) error {
	return s.apply(func(f *Store) error { return f.switchTo(cli, name) })
}

func (s *Store) switchTo(cli, name string) error {
	if cli == "antigravity" {
		v, ok := s.Find(cli, name)
		if !ok {
			return fmt.Errorf("no profile %s@%s", cli, name)
		}
		var err error
		if v.IsStandard {
			err = RestoreAntigravityGlobal()
		} else if v.Home != "" {
			err = SyncAntigravityToGlobal(v.Home)
		}
		if err != nil {
			return err
		}
	}
	return s.setDefault(cli, name)
}

// logins is cli's accounts: standard and every custom variant that is not a
// provider preset.
func (s *Store) logins(cli string) []Variant {
	return slices.DeleteFunc(s.ForCLI(cli), Variant.IsPreset)
}

// Rotate advances to cli's next login in round-robin order, standard
// included. Provider presets are another API, not another login.
func (s *Store) Rotate(cli string) (*Variant, error) {
	if !slices.Contains(SupportedCLIs, cli) {
		return nil, fmt.Errorf("profiles are not supported for %q", cli)
	}
	var next Variant
	err := s.apply(func(f *Store) error {
		vars := f.logins(cli)
		if len(vars) < 2 {
			return fmt.Errorf("%s has one login — add another with `swrm profile add %s@<name>`", cli, cli)
		}
		current := slices.IndexFunc(vars, func(v Variant) bool { return v.Default })
		next = vars[(current+1)%len(vars)]
		return f.switchTo(cli, next.Name)
	})
	if err != nil {
		return nil, err
	}
	return &next, nil
}

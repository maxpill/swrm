// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/config"
)

type legacyAccounts struct {
	Profiles []struct {
		CLI      string   `toml:"cli"`
		Name     string   `toml:"name"`
		Home     string   `toml:"home"`
		TokenRef string   `toml:"token_ref"`
		Default  bool     `toml:"default"`
		Failover []string `toml:"failover"`
		Note     string   `toml:"note"`
	} `toml:"profile"`
	Projects map[string]map[string]string `toml:"projects"`
}

type legacyPresets struct {
	Presets []struct {
		Name        string   `toml:"name"`
		Description string   `toml:"description"`
		Env         []string `toml:"env"`
	} `toml:"preset"`
}

// ParseAccountsFile reads a legacy accounts.toml as the variants and project
// bindings Load folds in from it.
func ParseAccountsFile(data []byte) (Store, error) {
	var la legacyAccounts
	if err := toml.Unmarshal(data, &la); err != nil {
		return Store{}, err
	}
	s := Store{Projects: la.Projects}
	for _, p := range la.Profiles {
		s.Variants = append(s.Variants, Variant{CLI: p.CLI, Name: p.Name, Home: p.Home, TokenRef: p.TokenRef,
			Default: p.Default, Failover: p.Failover, Description: p.Note})
	}
	return s, nil
}

func (s *Store) foldLegacy() error {
	accountsPath := LegacyAccountsPath()
	presetsPath := filepath.Join(config.Home(), "presets.toml")
	var migrated []string
	if data, err := os.ReadFile(accountsPath); err == nil {
		la, err := ParseAccountsFile(data)
		if err != nil {
			return fmt.Errorf("parse %s: %w", accountsPath, err)
		}
		for _, v := range la.Variants {
			s.addIfMissing(v)
		}
		for dir, byCLI := range la.Projects {
			for cli, name := range byCLI {
				if s.Projects[dir] == nil {
					s.Projects[dir] = map[string]string{}
				}
				if _, ok := s.Projects[dir][cli]; !ok {
					s.Projects[dir][cli] = name
				}
			}
		}
		migrated = append(migrated, accountsPath)
	} else if !os.IsNotExist(err) {
		return err
	}
	if data, err := os.ReadFile(presetsPath); err == nil {
		var lp legacyPresets
		if err := toml.Unmarshal(data, &lp); err != nil {
			return fmt.Errorf("parse %s: %w", presetsPath, err)
		}
		for _, p := range lp.Presets {
			s.addIfMissing(Variant{CLI: "claude", Name: p.Name, Description: p.Description, Env: p.Env})
		}
		migrated = append(migrated, presetsPath)
	} else if !os.IsNotExist(err) {
		return err
	}
	s.legacy = migrated
	return nil
}

// addIfMissing appends a legacy entry unless the store already has one of
// that name; a second default for the same CLI is demoted.
func (s *Store) addIfMissing(v Variant) {
	if v.CLI == "" || v.Name == "" || v.Name == "standard" {
		return
	}
	for _, have := range s.Variants {
		if have.CLI == v.CLI && have.Name == v.Name {
			return
		}
		if v.Default && have.CLI == v.CLI && have.Default {
			v.Default = false
		}
	}
	s.Variants = append(s.Variants, v)
}

// ValidateAccountsFile does the same for the legacy accounts.toml.
func ValidateAccountsFile(data []byte) error {
	var la legacyAccounts
	if err := toml.Unmarshal(data, &la); err != nil {
		return fmt.Errorf("not a valid accounts file: %w", err)
	}
	for _, p := range la.Profiles {
		if err := validateStored(p.CLI, p.Name, p.Home, nil); err != nil {
			return err
		}
	}
	return nil
}

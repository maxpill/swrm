// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/config"
)

// IsPreset reports a provider preset: env only, running on the default login.
func (v Variant) IsPreset() bool {
	return v.Home == "" && v.TokenRef == "" && len(v.Env) > 0
}

// IsNoOp reports a custom variant that launches exactly like standard.
func (v Variant) IsNoOp() bool {
	return !v.IsStandard && v.Home == "" && v.TokenRef == "" && len(v.Env) == 0
}

// EnvNames lists the variables the variant sets, without their values.
func (v Variant) EnvNames() []string {
	var out []string
	for _, kv := range v.Env {
		name, _, _ := strings.Cut(kv, "=")
		out = append(out, name)
	}
	return out
}

// Target is how a launch names the variant: claude@work.
func (v Variant) Target() string { return v.CLI + "@" + v.Name }

// LegacyAccountsPath is the accounts.toml Load folds in.
func LegacyAccountsPath() string { return filepath.Join(config.Home(), "accounts.toml") }

// BoundDirs lists the folders bound to cli's variant name, sorted.
func (s *Store) BoundDirs(cli, name string) []string {
	var out []string
	for dir, byCLI := range s.Projects {
		if byCLI[cli] == name {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return out
}

// Unbind drops dir's own binding for cli, only when it is want unless that is
// blank, and names the variant it held. A binding inherited from a folder
// above is not dir's to drop.
func (s *Store) Unbind(dir, cli, want string) (name string, err error) {
	err = s.apply(func(f *Store) error {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		key := config.RealPathKey(abs)
		for d, byCLI := range f.Projects {
			if byCLI[cli] == "" || config.RealPathKey(d) != key {
				continue
			}
			if want != "" && byCLI[cli] != want {
				return fmt.Errorf("%s uses %s@%s, not @%s", abs, cli, byCLI[cli], want)
			}
			name = byCLI[cli]
			delete(byCLI, cli)
			if len(byCLI) == 0 {
				delete(f.Projects, d)
			}
		}
		if name == "" {
			return fmt.Errorf("%s has no %s binding of its own", abs, cli)
		}
		return nil
	})
	return name, err
}

// SetFailover replaces the variants cli@name falls back to; none clears them.
func (s *Store) SetFailover(cli, name string, chain []string) error {
	return s.apply(func(f *Store) error {
		i, err := f.index(cli, name)
		if err != nil {
			return err
		}
		for j, n := range chain {
			if _, err := f.index(cli, n); err != nil {
				return fmt.Errorf("%w to fail over to", err)
			}
			if n == name || slices.Contains(chain[:j], n) {
				return fmt.Errorf("%s@%s cannot be in this failover list twice or fall back to itself", cli, n)
			}
		}
		f.Variants[i].Failover = chain
		return nil
	})
}

// SetToken stores a credential for the variant and records the reference.
func (s *Store) SetToken(cli, name, token string) error {
	return s.apply(func(f *Store) error {
		i, err := f.index(cli, name)
		if err != nil {
			return err
		}
		ref, err := storeToken(cli, name, f.Variants[i].Home, token)
		if err != nil {
			return err
		}
		f.Variants[i].TokenRef = ref
		return nil
	})
}

// Rename gives a variant a new name everywhere it is referenced. Its home
// stays where it is: Claude Code keys the keychain login by that path, so a
// moved home is a signed-out one. A stored token is keyed by name and is
// stored again; the old keychain item stays, as it does on Remove.
func (s *Store) Rename(cli, name, newName string) error {
	return s.apply(func(f *Store) error {
		i, err := f.index(cli, name)
		if err != nil {
			return err
		}
		if err := ValidateName(newName); err != nil {
			return err
		}
		if _, exists := f.Find(cli, newName); exists {
			return fmt.Errorf("%s@%s already exists", cli, newName)
		}
		v := &f.Variants[i]
		if v.TokenRef != "" {
			token, err := ResolveToken(cli, name, v.TokenRef, v.Home)
			if err != nil {
				return err
			}
			if v.TokenRef, err = storeToken(cli, newName, v.Home, token); err != nil {
				return err
			}
		}
		v.Name = newName
		for _, byCLI := range f.Projects {
			if byCLI[cli] == name {
				byCLI[cli] = newName
			}
		}
		for j := range f.Variants {
			if f.Variants[j].CLI != cli {
				continue
			}
			if k := slices.Index(f.Variants[j].Failover, name); k >= 0 {
				f.Variants[j].Failover[k] = newName
			}
		}
		return nil
	})
}

// index finds a custom variant.
func (s *Store) index(cli, name string) (int, error) {
	if name == "standard" {
		return -1, fmt.Errorf("standard is %s's own login, not a profile", cli)
	}
	i := slices.IndexFunc(s.Variants, func(v Variant) bool { return v.CLI == cli && v.Name == name })
	if i < 0 {
		return -1, fmt.Errorf("no profile %s@%s", cli, name)
	}
	return i, nil
}

// sharedHome refuses a second account in another variant's home: both would
// be one login under two names. With an env of its own it is a deliberate
// second way to launch that account.
func (s *Store) sharedHome(v Variant) error {
	if v.Home == "" || len(v.Env) > 0 {
		return nil
	}
	for _, have := range s.Variants {
		if have.CLI == v.CLI && have.Name != v.Name && len(have.Env) == 0 && have.Home != "" && filepath.Clean(have.Home) == filepath.Clean(v.Home) {
			return fmt.Errorf("%s is the home of %s, so %s would be the same login — use another name or --home", v.Home, have.Target(), v.Target())
		}
	}
	return nil
}

// keychainAddCommand builds a `security -i` call that reads its command from
// stdin, so the token never reaches argv, where every local process can read
// it. -U updates an existing item instead of erroring.
func keychainAddCommand(service, user, token string) (args []string, input string, err error) {
	if strings.ContainsAny(token, "\"\\\r\n") {
		return nil, "", fmt.Errorf("token contains a quote, backslash or newline")
	}
	return []string{"-i"}, fmt.Sprintf("add-generic-password -s %q -a %q -U -w \"%s\"\n", service, user, token), nil
}

// storeToken saves a credential where ResolveToken reads it and returns its reference.
func storeToken(cli, name, home, token string) (ref string, err error) {
	service := KeychainService(cli, name)
	ref = "keychain:" + service
	if runtime.GOOS != "darwin" {
		if home == "" {
			return "", fmt.Errorf("%s@%s has no home to hold a token file", cli, name)
		}
		return ref, config.WriteFileAtomic(filepath.Join(home, ".swrm-token"), []byte(token), 0o600)
	}
	args, input, err := keychainAddCommand(service, os.Getenv("USER"), token)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), keychainTimeout)
	defer cancel()
	cmd := SecurityCommand(ctx, args...)
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("keychain: %v: %s", err, strings.TrimSpace(string(out)))
	}
	// `security -i` exits 0 even when its command fails, so read it back.
	if got, err := ResolveToken(cli, name, ref, home); err != nil || got != token {
		return "", fmt.Errorf("keychain: the token was not stored for %s@%s", cli, name)
	}
	return ref, nil
}

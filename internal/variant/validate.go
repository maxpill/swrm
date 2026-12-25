// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
)

// ParseEnvList splits a comma-separated "NAME=VALUE, NAME=$VAR" list and
// validates every entry.
func ParseEnvList(list string) ([]string, error) {
	var out []string
	for _, e := range strings.Split(list, ",") {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		// A piece that does not start a NAME= is the previous value's own
		// comma: NO_PROXY=a.com,b.com.
		if name, _, ok := strings.Cut(e, "="); len(out) > 0 && (!ok || !store.ValidEnvName(name)) {
			out[len(out)-1] += "," + e
			continue
		}
		out = append(out, e)
	}
	return out, validateEnv(out)
}

func validateEnv(env []string) error {
	for _, kv := range env {
		if err := envEntryErr(kv); err != nil {
			return err
		}
	}
	return nil
}

// envEntryErr rejects an entry that is not NAME=VALUE without quoting any of
// it: the entry is often a pasted key, "=" padding included.
func envEntryErr(kv string) error {
	if name, _, ok := strings.Cut(kv, "="); ok && store.ValidEnvName(name) {
		return nil
	}
	return fmt.Errorf("an env entry is not NAME=VALUE (a NAME holds letters, digits and _, and does not start with a digit)")
}

// ValidateName rejects names that would break "<cli>@<name>" targets and the
// TUI's "account:<cli>:<name>" ids.
func ValidateName(name string) error {
	if name == "" || name == "standard" || name == "." || name == ".." {
		return fmt.Errorf("profile name cannot be %q", name)
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != '-' {
			return fmt.Errorf("profile name %q may only contain letters, digits, '.', '_' and '-'", name)
		}
	}
	return nil
}

func normalizeHome(home string) (string, error) {
	if home == "" {
		return "", nil
	}
	home, err := expandHome(home)
	if err != nil {
		return "", err
	}
	return filepath.Abs(home)
}

func expandHome(home string) (string, error) {
	if rest, ok := strings.CutPrefix(home, "~"); ok && (rest == "" || rest[0] == '/') {
		h, err := config.UserHome()
		if err != nil {
			return "", err
		}
		return h + rest, nil
	}
	return home, nil
}

// ValidateFile refuses a variants.toml that Load would accept but launch would misuse.
func ValidateFile(data []byte) error {
	var s Store
	if err := decodeStrict(data, &s); err != nil {
		return fmt.Errorf("not a valid variants file: %w", err)
	}
	seen := map[string]bool{}
	for _, v := range s.Variants {
		if err := validateStored(v.CLI, v.Name, v.Home, v.Env); err != nil {
			return err
		}
		k := v.CLI + "@" + v.Name
		if seen[k] {
			return fmt.Errorf("profile %s is defined twice", k)
		}
		seen[k] = true
	}
	return nil
}

func validateStored(cli, name, home string, env []string) error {
	if !slices.Contains(SupportedCLIs, cli) {
		return fmt.Errorf("profiles are not supported for %q", cli)
	}
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := validateEnv(env); err != nil {
		return fmt.Errorf("profile %s@%s: %w", cli, name, err)
	}
	if home != "" && !filepath.IsAbs(home) && home != "~" && !strings.HasPrefix(home, "~/") {
		return fmt.Errorf("profile %s@%s: home %q must be an absolute path or start with ~/", cli, name, home)
	}
	return nil
}

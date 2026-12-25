// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// Plugins lists the user-scope plugins enabled in this home's settings.json,
// each at the install path installed_plugins.json records for it. A plugin
// installed but switched off, or one scoped to a project, is not listed.
func (a *Adapter) Plugins() ([]adapter.Plugin, error) {
	var installed struct {
		Plugins map[string][]struct {
			Scope       string `json:"scope"`
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	data, err := os.ReadFile(filepath.Join(a.Home, "plugins", "installed_plugins.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &installed); err != nil {
		return nil, err
	}
	var settings struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
	}
	if data, err := os.ReadFile(filepath.Join(a.Home, "settings.json")); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	var out []adapter.Plugin
	for key, entries := range installed.Plugins {
		if !settings.EnabledPlugins[key] {
			continue
		}
		name, _, _ := strings.Cut(key, "@")
		for _, e := range entries {
			if e.Scope != "user" || e.InstallPath == "" {
				continue
			}
			if st, err := os.Stat(e.InstallPath); err != nil || !st.IsDir() {
				continue
			}
			out = append(out, adapter.Plugin{Name: name, Root: e.InstallPath})
			break
		}
	}
	// Root breaks a tie between one name from two marketplaces, or map order picks a different one each run.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Root < out[j].Root
	})
	return out, nil
}

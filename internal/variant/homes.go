// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import "github.com/maxpill/swrm/internal/store"

// ProfileHomes is every home variants.toml gives cli's variants; nil when it
// cannot be read.
func ProfileHomes(cli string) []string {
	s, err := Load()
	if err != nil {
		return nil
	}
	var out []string
	for _, v := range s.Variants {
		if v.CLI == cli && v.Home != "" {
			out = append(out, v.Home)
		}
	}
	return out
}

// SyncHomes lists the claude and codex variants that carry a home of their
// own: each holds a config of its own, which sync must reach. Antigravity
// profiles swap credentials into ~/.gemini and OpenCode ones only isolate
// data, so neither has a config home to sync.
func SyncHomes() ([]store.ProfileHome, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	var out []store.ProfileHome
	for _, v := range s.Variants {
		if v.Home != "" && (v.CLI == "claude" || v.CLI == "codex") {
			out = append(out, store.ProfileHome{CLI: v.CLI, Name: v.Name, Home: v.Home})
		}
	}
	return out, nil
}

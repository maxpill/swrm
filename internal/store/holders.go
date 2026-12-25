// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"slices"
	"sort"

	"github.com/maxpill/swrm/internal/adapter"
)

// Holders lists the CLIs whose own copy of a store item the next sync would
// adopt again if the store let go of it. kind is "skill", "command", "agent"
// or "mcp". Callers keep such an item and say why.
func (l Layout) Holders(kind, name string, installed []adapter.Installed) []string {
	var out []string
	for _, in := range installed {
		label := targetLabel(in.Adapter)
		for _, it := range l.discover(label, in.Adapter.ConfigTargets(), kind+":"+name) {
			if it.Kind == kind && it.Name == name && it.Skip == "" && !slices.Contains(out, label) {
				out = append(out, label)
			}
		}
	}
	sort.Strings(out)
	return out
}

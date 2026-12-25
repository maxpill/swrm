// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"

	"github.com/maxpill/swrm/internal/adapter"
)

// ProfileHome is a variant that launches its CLI with a home of its own
// (CLAUDE_CONFIG_DIR, CODEX_HOME). That home holds its own rules, MCP servers,
// skills and hooks, so it is a sync target beside the default one.
type ProfileHome struct {
	CLI  string
	Name string
	Home string
}

// profileAdapter is an adapter rooted at a profile's home. Its ID stays the
// CLI's, because manifests, hook commands and lock keys speak in CLI ids; the
// label is only for telling targets apart in reports.
type profileAdapter struct {
	adapter.Adapter
	label string
}

func targetLabel(a adapter.Adapter) string {
	if p, ok := a.(profileAdapter); ok {
		return p.label
	}
	return a.Info().ID
}

func isProfile(a adapter.Adapter) bool {
	_, ok := a.(profileAdapter)
	return ok
}

// withProfileHomes appends one target per profile home of an installed
// home-scoped CLI. A home that resolves to a target already present (the
// default home, or a duplicate) adds nothing. A failure to read the profiles
// is a note: the default homes must still sync, and ok is false.
func withProfileHomes(installed []adapter.Installed, opts SyncOptions, rep *SyncReport) (_ []adapter.Installed, ok bool) {
	if opts.Homes == nil {
		return installed, true
	}
	homes, err := opts.Homes()
	if err != nil {
		rep.Notes = append(rep.Notes, fmt.Sprintf("profile homes not synced: %v", err))
		return installed, false
	}
	out := append([]adapter.Installed(nil), installed...)
	seen := map[string]bool{}
	for _, in := range installed {
		seen[in.Adapter.Info().ID+"\x00"+in.Adapter.ConfigTargets().RulesFile] = true
	}
	for _, h := range homes {
		if h.Home == "" {
			continue
		}
		for _, in := range installed {
			base, ok := in.Adapter.(adapter.HomeScoped)
			if !ok || in.Adapter.Info().ID != h.CLI {
				continue
			}
			scoped := base.ForHome(h.Home)
			key := h.CLI + "\x00" + scoped.ConfigTargets().RulesFile
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, adapter.Installed{
				Adapter:   profileAdapter{Adapter: scoped, label: h.CLI + "@" + h.Name},
				Detection: in.Detection,
			})
		}
	}
	return out, true
}

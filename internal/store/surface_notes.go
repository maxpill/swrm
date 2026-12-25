// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// surfaceNotes are standing conditions a sync can see but not fix. They go in
// Notes, never Lines, so a steady-state sync still reads as unchanged.
func (l Layout) surfaceNotes(installed []adapter.Installed, primary, primaryRules string, noPull bool) []string {
	var notes []string
	for _, in := range installed {
		id := in.Adapter.Info().ID
		if n := ClaudeProjectScopeServers(in.Adapter.ConfigTargets().MCP); n > 0 {
			notes = append(notes, ProjectScopeAdvice(id, n))
		}
	}
	if data, err := os.ReadFile(primaryRules); err == nil {
		if _, has := ExtractBlock(string(data), MarkdownMarkers); has {
			notes = append(notes, fmt.Sprintf("rules: primary %s (%s) holds a swrm managed block, a copy written while it was not the primary — delete the block by hand; sync leaves this file alone", primary, primaryRules))
		}
	}
	if !noPull {
		remedy := fmt.Sprintf(`; name the CLI whose rules file you keep with [rules] primary = "<cli>" in %s`, l.ManifestPath())
		if primaryRules == "" {
			notes = append(notes, fmt.Sprintf("rules: primary %q has no rules file — nothing to pull%s", primary, remedy))
		} else {
			data, err := os.ReadFile(primaryRules)
			switch {
			case os.IsNotExist(err):
				notes = append(notes, fmt.Sprintf("rules: primary %s is missing (%s) — nothing to pull%s", primary, primaryRules, remedy))
			case err == nil && strings.TrimSpace(stripBlock(string(data), MarkdownMarkers)) == "":
				notes = append(notes, fmt.Sprintf("rules: primary %s is empty (%s) — nothing to pull%s", primary, primaryRules, remedy))
			}
		}
	}
	for _, in := range installed {
		if events, err := l.UntrustedHooks(in.Adapter.ConfigTargets().Hooks); err == nil && len(events) > 0 {
			id := in.Adapter.Info().ID
			notes = append(notes, fmt.Sprintf("%s skips swrm's %s hook(s) until they are approved in %s (/hooks)", id, strings.Join(events, ", "), id))
		}
	}
	if policy, err := hooks.Load(l.HookPolicyPath()); err == nil && len(policy.Rules) > 0 {
		var without []string
		for _, in := range installed {
			t := in.Adapter.ConfigTargets()
			if t.Hooks.ConfigPath == "" || t.Hooks.Contract == adapter.HooksNone {
				without = append(without, in.Adapter.Info().ID)
			}
		}
		if len(without) > 0 {
			notes = append(notes, fmt.Sprintf("guard policy not enforced in %s (no pre-command hook)", strings.Join(without, ", ")))
		}
	}
	return notes
}

const (
	backupMaxAge = 30 * 24 * time.Hour
	backupKeep   = 10
)

var backupDirName = regexp.MustCompile(`^(\d{8}-\d{6})(-\d+)?$`)

// pruneBackups removes timestamped backup dirs older than 30 days, always
// keeping the newest 10. Other dirs under state/backups (the antigravity
// credential backup) are not timestamped and are never touched.
func (l Layout) pruneBackups(now time.Time) {
	entries, err := os.ReadDir(l.BackupsDir())
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && backupDirName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for i, name := range names {
		if i < backupKeep {
			continue
		}
		stamp, err := time.ParseInLocation("20060102-150405", backupDirName.FindStringSubmatch(name)[1], time.Local)
		if err != nil || now.Sub(stamp) < backupMaxAge {
			continue
		}
		_ = os.RemoveAll(filepath.Join(l.BackupsDir(), name))
	}
}

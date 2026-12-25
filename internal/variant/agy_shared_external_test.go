// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/variant"
)

// AgyShared must name the paths sync writes, or a profile links to nothing.
func TestAgySharedMatchesTheAdaptersConfigTargets(t *testing.T) {
	home := t.TempDir()
	tg := (&antigravity.Adapter{Home: filepath.Join(home, ".gemini", "antigravity-cli")}).ConfigTargets()
	for _, p := range []string{tg.RulesFile, tg.SkillsDir, tg.Agents.Dir, tg.Hooks.ConfigPath, tg.MCP.Path, tg.MemoryDir} {
		rel, err := filepath.Rel(home, p)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(variant.AgyShared, filepath.ToSlash(rel)) {
			t.Errorf("AgyShared lacks %s", rel)
		}
	}
}

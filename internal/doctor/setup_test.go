// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A store that never synced gets one "sync not set up" row and nothing for --fix to sync: --fix must never run the first full sync on its own.
func TestNeverSyncedStoreShowsOneSetupRowAndNothingToSync(t *testing.T) {
	l := doctorLayout(t)
	mustWrite(t, filepath.Join(l.SkillsDir(), "deploy", "SKILL.md"), "---\nname: deploy\n---\n")
	stub := detectedStub{targetsStub{id: "claude", t: adapter.ConfigTargets{SkillsDir: filepath.Join(t.TempDir(), "skills")}}, "1.0"}
	saved := adapter.All()
	adapter.Reset([]adapter.Adapter{stub})
	t.Cleanup(func() { adapter.Reset(saved) })

	rows := func() (setup []Check, fixable []Check) {
		for _, c := range Run(context.Background(), l) {
			if c.Name == "sync" {
				setup = append(setup, c)
			}
			if c.Status != OK && c.Status != Skip && c.Treatment == TreatmentSync {
				fixable = append(fixable, c)
			}
		}
		return setup, fixable
	}
	setup, fixable := rows()
	if len(setup) != 1 || setup[0].Status != Skip || !strings.Contains(setup[0].Detail, "swrm sync --dry-run") {
		t.Errorf("setup rows = %+v, want one information row naming `swrm sync --dry-run`", setup)
	}
	if len(fixable) > 0 {
		t.Errorf("--fix would sync a store that never synced: %+v", fixable)
	}
	if _, err := os.Stat(l.LockPath()); err == nil {
		t.Fatal("doctor wrote the lock")
	}

	syncStubs(t, l, stub)
	mustWrite(t, filepath.Join(l.SkillsDir(), "review", "SKILL.md"), "---\nname: review\n---\n")
	setup, fixable = rows()
	if len(setup) != 0 {
		t.Errorf("after a sync: setup rows = %+v", setup)
	}
	if len(fixable) == 0 {
		t.Error("after a sync an unlinked skill is no longer offered to --fix")
	}
}

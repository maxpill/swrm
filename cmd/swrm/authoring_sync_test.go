// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store"
)

// `swrm policy add … --sync` prints standing conditions (an untrusted codex hook, a CLI without a guard) and items found but not adopted.
func TestAuthoringSyncPrintsNotesAndPending(t *testing.T) {
	profileSyncFixture(t, false)
	t.Setenv("SWRM_BIN", "") // no absolute swrm to pin: a standing Note, not a Line
	l := store.Default()
	if err := (&store.Manifest{Sync: store.SyncSettings{OneWay: true}}).Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	claudeHome := os.Getenv("CLAUDE_CONFIG_DIR")
	skill := filepath.Join(claudeHome, "skills", "local-only")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: local-only\ndescription: x\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := capture(t, func() error {
		return runPolicyAdd(l, []string{"--id", "x", "--deny", "--match", "rm -rf /*", "--sync"})
	})
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	for _, want := range []string{"hooks not written", "local-only", "swrm sync --adopt"} {
		if !strings.Contains(out, want) {
			t.Errorf("--sync output lacks %q:\n%s", want, out)
		}
	}
}

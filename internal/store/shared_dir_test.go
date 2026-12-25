// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// Two CLIs can reach one skills dir, one through a symlinked parent; the first sync must keep every link both want.
func TestFirstSyncIntoASharedSkillsDirKeepsEveryLink(t *testing.T) {
	for _, linkFirst := range []bool{true, false} {
		l := testLayout(t)
		addSkill(t, l, "one")
		addSkill(t, l, "two")
		writeFile(t, l.ManifestPath(), "version = 1\n[skills]\ndisabled = [\"a:one\", \"b:two\"]\n")
		base := t.TempDir()
		real, link := filepath.Join(base, "real"), filepath.Join(base, "link")
		if err := os.Mkdir(real, 0o755); err != nil {
			t.Fatal(err)
		}
		symlink(t, real, link)
		dirs := [2]string{filepath.Join(real, "skills"), filepath.Join(link, "skills")}
		if linkFirst {
			dirs[0], dirs[1] = dirs[1], dirs[0]
		}
		reg := syncRegistry(t,
			syncStub{id: "a", t: adapter.ConfigTargets{SkillsDir: dirs[0]}},
			syncStub{id: "b", t: adapter.ConfigTargets{SkillsDir: dirs[1]}})
		dry, err := l.Sync(context.Background(), SyncOptions{Registry: reg, DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		if err != nil || len(rep.Errs) > 0 {
			t.Fatal(err, rep.Errs)
		}
		for _, name := range []string{"one", "two"} {
			if owned, _ := l.ownsLink(filepath.Join(real, "skills", name)); !owned {
				t.Errorf("link first %v: %s is not linked: %q", linkFirst, name, rep.Lines)
			}
		}
		if len(dry.Lines) != len(rep.Lines) {
			t.Errorf("dry run %q, real run %q", dry.Lines, rep.Lines)
		}
		again, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		if err != nil || again.Changed() {
			t.Errorf("link first %v: second sync: %v %q", linkFirst, err, again.Lines)
		}
	}
}

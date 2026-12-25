// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func skipCaseSensitive(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "A")); err != nil {
		t.Skip("case-sensitive volume")
	}
}

// On a case-insensitive volume the user's `Deploy.md` is the store's `deploy`:
// it is left alone and the rest of the pass goes on.
func TestDifferentlyCasedFilesAreTheUsers(t *testing.T) {
	skipCaseSensitive(t)
	f := newItemsFixture(t)
	writeFile(t, f.l.CommandPath("deploy"), "---\ndescription: d\n---\nstore\n")
	writeFile(t, f.l.CommandPath("zeta"), "---\ndescription: z\n---\nstore\n")
	writeFile(t, f.l.AgentPath("plan"), "---\nname: plan\ndescription: store plan\n---\nstore\n")
	writeFile(t, f.l.SkillPath("foo"), "---\nname: foo\ndescription: f\n---\nstore\n")
	writeFile(t, f.l.SkillPath("zskill"), "---\nname: zskill\ndescription: z\n---\nstore\n")
	mine := filepath.Join(f.claude, "commands", "Deploy.md")
	writeFile(t, mine, "my own deploy\n")
	writeFile(t, filepath.Join(f.claude, "skills", "Foo", "SKILL.md"), "my own\n")

	for _, dry := range []bool{true, false} {
		rep := f.sync(SyncOptions{DryRun: dry})
		if !dry {
			if got := read(t, mine); got != "my own deploy\n" {
				t.Fatalf("hand-written Deploy.md overwritten:\n%s", got)
			}
			if got := read(t, filepath.Join(f.claude, "skills", "Foo", "SKILL.md")); got != "my own\n" {
				t.Fatalf("hand-written Foo skill replaced:\n%s", got)
			}
			if _, err := os.Lstat(filepath.Join(f.claude, "skills", "zskill")); err != nil {
				t.Errorf("a case clash stopped the remaining skill links: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(f.claude, "commands", "zeta.md")); err != nil {
				t.Errorf("a case clash stopped the remaining commands: %v", err)
			}
		}
		if !strings.Contains(strings.Join(rep.Notes, "\n"), "skipped-foreign") {
			t.Errorf("dry=%v: no skipped-foreign note:\n%s", dry, strings.Join(rep.Notes, "\n"))
		}
	}
}

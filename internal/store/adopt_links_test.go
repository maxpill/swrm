// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A link inside an adopted skill (lib -> ~/dotfiles/lib) is copied as a link: following it would copy the target into the store and every CLI.
func TestAdoptionKeepsALinkInsideASkillALink(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	dotfiles := t.TempDir()
	if err := os.WriteFile(filepath.Join(dotfiles, "util.sh"), []byte("echo hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cliSkills := filepath.Join(t.TempDir(), "skills")
	entry := writeSkillDir(t, cliSkills, "foo", "# foo\n")
	if err := os.Symlink(dotfiles, filepath.Join(entry, "lib")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cliSkills, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../shared", filepath.Join(entry, "up")); err != nil {
		t.Fatal(err)
	}
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{SkillsDir: cliSkills}})
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil || len(rep.Errs) > 0 {
		t.Fatal(err, rep.Errs)
	}
	stored := filepath.Join(l.SkillsDir(), "foo", "lib")
	if st, err := os.Lstat(stored); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("store/skills/foo/lib is not a link: %v %v", st, err)
	}
	if got, _ := os.Readlink(stored); got != dotfiles {
		t.Errorf("lib -> %q, want %q", got, dotfiles)
	}
	if !SameFile(filepath.Join(l.SkillsDir(), "foo", "up"), filepath.Join(cliSkills, "shared")) {
		t.Error("a relative link out of the skill no longer reaches its target")
	}
	if data, err := os.ReadFile(filepath.Join(entry, "lib", "util.sh")); err != nil || string(data) != "echo hi\n" {
		t.Errorf("the CLI's lib link no longer works: %q %v", data, err)
	}
}

// A skill folder the size of a repo is not adopted; sync says why.
func TestAdoptionSkipsASkillTooBigToShare(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	cliSkills := filepath.Join(t.TempDir(), "skills")
	entry := writeSkillDir(t, cliSkills, "repo", "# repo\n")
	for i := range maxSkillFiles {
		if err := os.WriteFile(filepath.Join(entry, fmt.Sprintf("f%d", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{SkillsDir: cliSkills}})
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.SkillDir("repo")); err == nil {
		t.Error("a repo-sized skill was copied into the store")
	}
	noted := false
	for _, n := range rep.Notes {
		noted = noted || strings.Contains(n, "repo") && strings.Contains(n, "not shared")
	}
	if !noted {
		t.Errorf("no note about the skipped skill: %v", rep.Notes)
	}
	if st, err := os.Lstat(entry); err != nil || !st.IsDir() {
		t.Error("the skipped skill's folder was replaced")
	}
}

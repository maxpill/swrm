// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

// skillsFixture builds a canonical store with the named skills and a CLI
// skills dir, and returns both paths.
func skillsFixture(t *testing.T, names ...string) (store.Layout, string) {
	t.Helper()
	root := t.TempDir()
	l := store.Layout{Root: filepath.Join(root, "store")}
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		dir := filepath.Join(l.SkillsDir(), n)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# "+n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cliDir := filepath.Join(root, "cli", "skills")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return l, cliDir
}

func link(t *testing.T, l store.Layout, cliDir, name string) {
	t.Helper()
	if err := os.Symlink(filepath.Join(l.SkillsDir(), name), filepath.Join(cliDir, name)); err != nil {
		t.Fatal(err)
	}
}

// realDir stands in for a skill the user made by hand, which swrm must leave
// alone rather than claim.
func realDir(t *testing.T, cliDir, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cliDir, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

func check(l store.Layout, cliDir string) Check {
	return skillLinkCheck(l, "test", adapter.ConfigTargets{SkillsDir: cliDir}, &store.Manifest{})
}

// A hand-made directory that shares a skill's name is not a linked skill and must not be claimed as one.
func TestSkillCheckDoesNotClaimForeignDirectories(t *testing.T) {
	l, cliDir := skillsFixture(t, "alpha", "beta", "gamma")
	for _, n := range []string{"alpha", "beta", "gamma"} {
		realDir(t, cliDir, n)
	}

	got := check(l, cliDir)
	if strings.HasPrefix(got.Detail, "3 linked") {
		t.Errorf("detail = %q — swrm links none of these", got.Detail)
	}
	if !strings.Contains(got.Detail, "0 linked") || !strings.Contains(got.Detail, "3 yours") {
		t.Errorf("detail = %q, want 0 linked and 3 left alone", got.Detail)
	}
	if got.Status != OK {
		t.Errorf("status = %v — leaving your own skills alone is not a problem", got.Status)
	}
}

func TestSkillCheckCountsOwnedLinks(t *testing.T) {
	l, cliDir := skillsFixture(t, "alpha", "beta", "gamma")
	link(t, l, cliDir, "alpha")
	link(t, l, cliDir, "beta")
	realDir(t, cliDir, "gamma")

	got := check(l, cliDir)
	if !strings.Contains(got.Detail, "2 linked") || !strings.Contains(got.Detail, "1 yours") {
		t.Errorf("detail = %q, want 2 linked and 1 left alone", got.Detail)
	}
}

func TestSkillCheckWarnsOnMissing(t *testing.T) {
	l, cliDir := skillsFixture(t, "alpha", "beta")
	link(t, l, cliDir, "alpha")

	got := check(l, cliDir)
	if got.Status != Warn {
		t.Errorf("status = %v, want Warn", got.Status)
	}
	if !strings.Contains(got.Detail, "1 not linked") {
		t.Errorf("detail = %q", got.Detail)
	}
}

// A link into the store whose target no longer exists is a real failure —
// the CLI tries to load it and finds nothing. This happens when a skill is
// renamed in the store: the skill is still listed, but the old link dangles.
//
// (Note the adjacent gap: if a skill is *deleted* from the store, it drops
// out of l.Skills() and doctor stops looking at it entirely. `swrm sync`
// still cleans those links up, since it walks the CLI directory rather than
// the store.)
func TestSkillCheckFailsOnDanglingLink(t *testing.T) {
	l, cliDir := skillsFixture(t, "alpha")
	// Point at a store path that doesn't exist, as a rename would leave.
	if err := os.Symlink(filepath.Join(l.SkillsDir(), "alpha-renamed"),
		filepath.Join(cliDir, "alpha")); err != nil {
		t.Fatal(err)
	}

	got := check(l, cliDir)
	if got.Status != Fail {
		t.Errorf("status = %v, want Fail", got.Status)
	}
	if !strings.Contains(got.Detail, "broken") {
		t.Errorf("detail = %q", got.Detail)
	}
}

func TestSkillCheckUnsupportedWhenNoSkillsDir(t *testing.T) {
	l, _ := skillsFixture(t)
	got := skillLinkCheck(l, "cursor", adapter.ConfigTargets{}, &store.Manifest{})
	if got.Status != Skip {
		t.Errorf("status = %v, want Skip", got.Status)
	}
}

// A skill an agent wrote into one CLI's dir reaches no other CLI until it is adopted, and doctor reports it until then.
func TestAdoptCheckReportsWhatTheStoreLacks(t *testing.T) {
	l, cliDir := skillsFixture(t, "alpha")
	link(t, l, cliDir, "alpha")
	tg := adapter.ConfigTargets{SkillsDir: cliDir}
	if c := adoptCheck(l, "test", tg); c != nil {
		t.Fatalf("nothing to adopt, got %+v", *c)
	}
	realDir(t, cliDir, "beta")
	if err := os.WriteFile(filepath.Join(cliDir, "beta", "SKILL.md"), []byte("# beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := adoptCheck(l, "test", tg)
	if c == nil || c.Status != Warn || !strings.Contains(c.Detail, "beta") || !strings.Contains(c.Detail, "--adopt") {
		t.Fatalf("got %+v, want a warning naming beta and --adopt", c)
	}
	if c.Treatment != TreatmentNone {
		t.Error("adoption is never automatic, so doctor --fix must not treat it")
	}
}

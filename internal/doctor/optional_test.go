// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// gh is optional: without it doctor still reads "all good".
func TestMissingGhIsInformation(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, c := range toolChecks() {
		if c.Name == "gh" && c.Status != Skip {
			t.Errorf("gh row = %+v, want Skip", c)
		}
	}
}

// "Not shared" means another CLI lacks it; with one CLI there is no other.
func TestNotSharedNeedsASecondCLI(t *testing.T) {
	l := doctorLayout(t)
	mustWrite(t, l.LockPath(), "{}")
	skills := filepath.Join(t.TempDir(), "skills")
	mustWrite(t, filepath.Join(skills, "mine", "SKILL.md"), "---\nname: mine\n---\n")
	one := detectedStub{targetsStub{id: "claude", t: adapter.ConfigTargets{SkillsDir: skills}}, "1.0"}
	two := detectedStub{targetsStub{id: "codex", t: adapter.ConfigTargets{SkillsDir: filepath.Join(t.TempDir(), "other")}}, "1.0"}
	saved := adapter.All()
	t.Cleanup(func() { adapter.Reset(saved) })
	notShared := func(stubs ...adapter.Adapter) int {
		adapter.Reset(stubs)
		n := 0
		for _, c := range Run(context.Background(), l) {
			if c.Name == "not shared" {
				n++
			}
		}
		return n
	}
	if n := notShared(one); n != 0 {
		t.Errorf("one CLI installed: %d not-shared rows, want 0", n)
	}
	if n := notShared(one, two); n != 1 {
		t.Errorf("two CLIs installed: %d not-shared rows, want 1", n)
	}
}

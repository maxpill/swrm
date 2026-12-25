// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"os"
	"strings"
	"testing"
)

// A missing policy.toml while the lock holds a hook is a failure, not "nothing canonical".
func TestDoctorFailsWhenAStoreSourceIsMissing(t *testing.T) {
	l, lock, targets, _ := syncedClaudeHooks(t)
	lock.Record("claude", "hooks", targets.Hooks.ConfigPath, "payload")
	if err := lock.Save(l.LockPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(l.HookPolicyPath()); err != nil {
		t.Fatal(err)
	}
	for _, c := range Run(context.Background(), l) {
		if c.Name == "store hooks" {
			if c.Status != Fail || !strings.Contains(c.Detail, "missing") {
				t.Errorf("check = %+v", c)
			}
			return
		}
	}
	t.Error("no check for the missing policy")
}

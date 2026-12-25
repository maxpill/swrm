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

func TestPermissionsCheck(t *testing.T) {
	l := store.Layout{Root: filepath.Join(t.TempDir(), "store")}
	if err := os.MkdirAll(filepath.Dir(l.HookPolicyPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	policy := "[[rule]]\nid=\"w\"\nmatch=[\"wipefs *\"]\ndecision=\"deny\"\n[[rule]]\nid=\"re\"\nmatch=[\"x.*\"]\nmatch_type=\"regex\"\ndecision=\"deny\"\n"
	if err := os.WriteFile(l.HookPolicyPath(), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	targets := adapter.ConfigTargets{Permissions: adapter.PermissionsSpec{Path: path, Format: adapter.PermissionsClaude}}
	lock := &store.Lock{}
	check := func() Check { return permissionsCheck(l, lock, "claude", targets)[0] }

	if c := check(); c.Status != Warn || c.Treatment != TreatmentSync {
		t.Errorf("never written: %+v", c)
	}
	if _, err := l.SyncPermissions("claude", targets.Permissions, nil, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if c := check(); c.Status != OK || !strings.Contains(c.Detail, "only the hook enforces — regex: re") {
		t.Errorf("in place: %+v", c)
	}
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := check(); c.Status != Fail {
		t.Errorf("broken file: %+v", c)
	}
	if got := permissionsCheck(l, lock, "cursor", adapter.ConfigTargets{}); got != nil {
		t.Errorf("a CLI without native rules has a row: %+v", got)
	}
}

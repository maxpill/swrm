// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func writeCanonicalRules(t *testing.T, l Layout, body string) {
	t.Helper()
	if err := writeFileAtomic(l.RulesFile(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestManagedBlockInsertPreservesUserContent(t *testing.T) {
	l := testLayout(t)
	writeCanonicalRules(t, l, "# Shared rules\n- use uv\n")
	target := filepath.Join(t.TempDir(), "CLAUDE.md")
	userContent := "# My own instructions\ndo not touch\n"
	_ = os.WriteFile(target, []byte(userContent), 0o644)

	targets := adapter.ConfigTargets{RulesFile: target, RulesStrategy: adapter.ManagedBlock}
	payload, changed, _, err := l.SyncRules("claude", targets, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || payload == "" {
		t.Fatal("expected change on first sync")
	}
	got, _ := os.ReadFile(target)
	if !strings.HasPrefix(string(got), userContent) {
		t.Error("user content not preserved at top")
	}
	if !strings.Contains(string(got), "- use uv") {
		t.Error("canonical body missing")
	}
	// Backup of the pre-touch file must exist.
	matches, _ := filepath.Glob(filepath.Join(l.BackupsDir(), "*", "CLAUDE.md"))
	if len(matches) != 1 {
		t.Errorf("want 1 backup, got %v", matches)
	}

	// Idempotent: second run, no change.
	_, changed, _, err = l.SyncRules("claude", targets, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("second sync must be a no-op")
	}

	// Canonical update replaces only the block.
	writeCanonicalRules(t, l, "# Shared rules v2\n")
	_, changed, _, _ = l.SyncRules("claude", targets, false)
	if !changed {
		t.Fatal("update not applied")
	}
	got, _ = os.ReadFile(target)
	if !strings.HasPrefix(string(got), userContent) || strings.Contains(string(got), "- use uv") {
		t.Errorf("block replace corrupted file:\n%s", got)
	}
}

func TestEmptyCanonicalRulesIsNoop(t *testing.T) {
	l := testLayout(t)
	target := filepath.Join(t.TempDir(), "CLAUDE.md")
	targets := adapter.ConfigTargets{RulesFile: target, RulesStrategy: adapter.ManagedBlock}
	_, changed, _, err := l.SyncRules("claude", targets, false)
	if err != nil || changed {
		t.Errorf("empty canonical must be a no-op: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Error("target file must not be created")
	}
}

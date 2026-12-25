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
	"github.com/maxpill/swrm/internal/store"
)

// rulesFixture builds a store with canonical rules and returns it plus a
// directory to put CLI instructions files in.
func rulesFixture(t *testing.T, canonical string) (store.Layout, string) {
	t.Helper()
	root := t.TempDir()
	l := store.Layout{Root: filepath.Join(root, "store")}
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if canonical != "" {
		if err := os.WriteFile(l.RulesFile(), []byte(canonical), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cliDir := filepath.Join(root, "cli")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return l, cliDir
}

// Doctor applies the same primary rule as the sync engine: sync never writes the primary or files symlinked to it, so doctor must not report them as unmaterialized.
func TestRulesCheckAgreesWithSyncAboutThePrimary(t *testing.T) {
	l, cliDir := rulesFixture(t, "# canonical\n- use uv\n")
	primaryFile := filepath.Join(cliDir, "CLAUDE.md")
	if err := os.WriteFile(primaryFile, []byte("# canonical\n- use uv\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The real machine's layout: codex's AGENTS.md is a symlink to it.
	linked := filepath.Join(cliDir, "AGENTS.md")
	if err := os.Symlink(primaryFile, linked); err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}

	t.Run("the primary is a source, not a target", func(t *testing.T) {
		got := rulesCheck(l, lock, "claude",
			adapter.ConfigTargets{RulesFile: primaryFile, RulesStrategy: adapter.ManagedBlock},
			"claude", primaryFile)
		if got.Status != OK {
			t.Errorf("status = %v, want OK: %s", got.Status, got.Detail)
		}
		if !strings.Contains(got.Detail, "primary") {
			t.Errorf("detail = %q", got.Detail)
		}
	})

	t.Run("a symlink to the primary is the primary", func(t *testing.T) {
		got := rulesCheck(l, lock, "codex",
			adapter.ConfigTargets{RulesFile: linked, RulesStrategy: adapter.ManagedBlock},
			"claude", primaryFile)
		if got.Status != OK {
			t.Errorf("status = %v, want OK: %s", got.Status, got.Detail)
		}
		if !strings.Contains(got.Detail, "symlink") {
			t.Errorf("detail = %q", got.Detail)
		}
	})

	// A file the CLI owns still gets the real drift check.
	t.Run("an independent file is still checked", func(t *testing.T) {
		own := filepath.Join(cliDir, "own.md")
		if err := os.WriteFile(own, []byte("# mine, no managed block\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := rulesCheck(l, lock, "opencode",
			adapter.ConfigTargets{RulesFile: own, RulesStrategy: adapter.ManagedBlock},
			"claude", primaryFile)
		if got.Status != Warn {
			t.Errorf("status = %v, want Warn — this file really has not been synced", got.Status)
		}
		if !strings.Contains(got.Detail, "swrm sync") {
			t.Errorf("detail does not say what to do: %q", got.Detail)
		}
	})

	// And once it carries the block, it passes.
	t.Run("a materialized file passes", func(t *testing.T) {
		synced := filepath.Join(cliDir, "synced.md")
		body, _, err := store.UpsertBlock("# mine\n", "# canonical\n- use uv\n", store.MarkdownMarkers)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(synced, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got := rulesCheck(l, lock, "opencode",
			adapter.ConfigTargets{RulesFile: synced, RulesStrategy: adapter.ManagedBlock},
			"claude", primaryFile)
		if got.Status != OK {
			t.Errorf("status = %v, want OK: %s", got.Status, got.Detail)
		}
	})
}

// Sync refuses an unknown primary and pushes no rules; doctor says so once
// instead of a drift warning per CLI that sync will never clear.
func TestUnknownRulesPrimaryFailsAndSkipsRulesChecks(t *testing.T) {
	l := doctorLayout(t)
	m := &store.Manifest{Rules: store.RulesSettings{Primary: "gemini"}}
	if err := m.Save(l.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range Run(context.Background(), l) {
		if c.Name == "rules primary" && c.Status == Fail && strings.Contains(c.Detail, `"gemini"`) {
			found = true
		}
	}
	if !found {
		t.Error("no failing rules primary row")
	}
	if err := os.WriteFile(l.RulesFile(), []byte("# canonical\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "own.md")
	if err := os.WriteFile(own, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := rulesCheck(l, &store.Lock{}, "codex", adapter.ConfigTargets{RulesFile: own, RulesStrategy: adapter.ManagedBlock}, "", ""); got.Status != Skip {
		t.Errorf("rules check without a known primary = %+v, want Skip", got)
	}
}

// The primary is the one rules file nothing else repairs: when it is missing or empty, no rules reach any CLI, so the check must warn.
func TestRulesCheckWarnsOnAMissingOrEmptyPrimary(t *testing.T) {
	l, cliDir := rulesFixture(t, "# canonical\n")
	primaryFile := filepath.Join(cliDir, "CLAUDE.md")
	targets := adapter.ConfigTargets{RulesFile: primaryFile, RulesStrategy: adapter.ManagedBlock}

	remedy := `[rules] primary = "<cli>"`
	if got := rulesCheck(l, &store.Lock{}, "claude", targets, "claude", primaryFile); got.Status != Warn || !strings.Contains(got.Detail, primaryFile) || !strings.Contains(got.Detail, remedy) {
		t.Errorf("missing primary: %+v", got)
	}
	if err := os.WriteFile(primaryFile, []byte(" \n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := rulesCheck(l, &store.Lock{}, "claude", targets, "claude", primaryFile); got.Status != Warn || !strings.Contains(got.Detail, "empty") || !strings.Contains(got.Detail, remedy) {
		t.Errorf("empty primary: %+v", got)
	}
}

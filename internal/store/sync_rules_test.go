// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// PullRules is the only path by which prose travels backwards, so what it
// picks up and what it refuses matter more than the rest of the engine.
func TestPullRulesTakesThePrimaryFileVerbatim(t *testing.T) {
	l := testLayout(t)
	primary := filepath.Join(t.TempDir(), "CLAUDE.md")
	body := "# Ana — Global Instructions\n\n- use uv, never bare pip\n"
	if err := os.WriteFile(primary, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	changed, _, err := l.PullRules(primary, false)
	if err != nil || !changed {
		t.Fatalf("PullRules() = %v, %v", changed, err)
	}
	got, _ := l.CanonicalRules()
	if strings.TrimSpace(got) != strings.TrimSpace(body) {
		t.Errorf("canonical rules = %q, want the primary file's body", got)
	}

	// A second pull with nothing changed must report no change, or the sync
	// log claims work on every launch.
	if changed, _, _ := l.PullRules(primary, false); changed {
		t.Error("an unchanged primary file reported a change")
	}
}

// The push writes a managed block into the CLIs' files. If the pull then read
// that block back, every sync would nest another copy of the rules inside
// the rules. This is the loop that has to stay closed.
func TestPullRulesStripsTheManagedBlock(t *testing.T) {
	l := testLayout(t)
	primary := filepath.Join(t.TempDir(), "CLAUDE.md")
	own := "# my own instructions\n"
	withBlock := own + "\n" + MarkdownMarkers.Start + "\ncanonical text\n" + MarkdownMarkers.End + "\n"
	if err := os.WriteFile(primary, []byte(withBlock), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := l.PullRules(primary, false); err != nil {
		t.Fatal(err)
	}
	got, _ := l.CanonicalRules()
	if strings.Contains(got, MarkdownMarkers.Start) {
		t.Errorf("the managed block was pulled into the store:\n%s", got)
	}
	if strings.TrimSpace(got) != strings.TrimSpace(own) {
		t.Errorf("canonical rules = %q, want only the hand-written part", got)
	}

	// And it must converge: pulling the result again changes nothing.
	if changed, _, _ := l.PullRules(primary, false); changed {
		t.Error("a second pull of the same file changed the store")
	}
}

func TestPullRulesLeavesTheStoreAloneOnDryRunAndEmptyInput(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	primary := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(primary, []byte("# rules\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changed, _, err := l.PullRules(primary, true)
	if err != nil || !changed {
		t.Fatalf("dry run = %v, %v — it must still report the change", changed, err)
	}
	if got, _ := l.CanonicalRules(); got != "" {
		t.Errorf("dry run wrote %q to the store", got)
	}

	// A primary that does not exist, is empty, or is nothing but a managed
	// block must not blank out canonical rules that already exist.
	writeCanonicalRules(t, l, "# existing\n")
	for name, body := range map[string]string{
		"empty":      "",
		"blank":      "   \n\n",
		"block only": MarkdownMarkers.Start + "\ncanonical\n" + MarkdownMarkers.End + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "CLAUDE.md")
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if changed, _, err := l.PullRules(p, false); changed || err != nil {
				t.Errorf("PullRules() = %v, %v — want no change", changed, err)
			}
			if got, _ := l.CanonicalRules(); strings.TrimSpace(got) != "# existing" {
				t.Errorf("canonical rules became %q", got)
			}
		})
	}
	if _, _, err := l.PullRules(filepath.Join(dir, "does-not-exist.md"), false); err != nil {
		t.Errorf("a missing primary file is an error: %v", err)
	}
}

func TestManifestSyncDefaults(t *testing.T) {
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	m, err := LoadManifest(l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	if !m.Sync.AutoEnabled() || l.AutoSync(m) {
		t.Error("with no manifest the default is on but AutoSync must stay off until the user opts in")
	}
	if m.Sync.Adopt {
		t.Error("adoption defaults to on; it requires confirmation")
	}
	if m.Rules.PrimaryCLI() != DefaultRulesPrimary {
		t.Errorf("rules primary = %q", m.Rules.PrimaryCLI())
	}

	// An explicit false must survive a save/load round trip — the difference
	// between "unset" and "off" is the whole reason Auto is a pointer.
	path := filepath.Join(t.TempDir(), "manifest.toml")
	off := false
	m.Sync.Auto = &off
	m.Rules.Primary = "codex"
	if err := m.Save(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Sync.AutoEnabled() {
		t.Error("sync on launch came back on after being turned off")
	}
	if reloaded.Rules.PrimaryCLI() != "codex" {
		t.Errorf("rules primary = %q after reload", reloaded.Rules.PrimaryCLI())
	}
}

func rulesRegistry(t *testing.T, dir string) (adapter.Registry, string, string) {
	t.Helper()
	claude, codex := filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, "AGENTS.md")
	writeFile(t, claude, "# my rules\n")
	writeFile(t, codex, "# codex notes\n")
	return syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{RulesFile: claude, RulesStrategy: adapter.ManagedBlock}},
		syncStub{id: "codex", t: adapter.ConfigTargets{RulesFile: codex, RulesStrategy: adapter.ManagedBlock}},
	), claude, codex
}

// An unknown primary is an error that pulls and pushes nothing, so no file gets a managed copy of the rules.
func TestUnknownRulesPrimaryIsAnErrorAndPushesNothing(t *testing.T) {
	l := testLayout(t)
	writeCanonicalRules(t, l, "# my rules\n")
	reg, claude, codex := rulesRegistry(t, t.TempDir())
	setDisabled(t, l, func(m *Manifest) { m.Rules.Primary = "gemini" })

	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rep.Errs, func(e error) bool { return strings.Contains(e.Error(), `"gemini"`) }) {
		t.Errorf("errs = %v, want the unknown primary named", rep.Errs)
	}
	if got := read(t, claude); got != "# my rules\n" {
		t.Errorf("CLAUDE.md written:\n%s", got)
	}
	if got := read(t, codex); got != "# codex notes\n" {
		t.Errorf("AGENTS.md written:\n%s", got)
	}
	if hasLine(rep.Notes, "has no rules file") {
		t.Errorf("a second note for the same cause:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

func TestManagedBlockInThePrimaryIsNoted(t *testing.T) {
	l := testLayout(t)
	writeCanonicalRules(t, l, "# my rules\n")
	reg, claude, _ := rulesRegistry(t, t.TempDir())
	damaged, _, err := UpsertBlock("# my rules\n", "# my rules\n", MarkdownMarkers)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, claude, damaged)

	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil || len(rep.Errs) > 0 {
		t.Fatal(err, rep.Errs)
	}
	if !hasLine(rep.Notes, claude, "managed block") {
		t.Errorf("no note about the block in the primary:\n%s", strings.Join(rep.Notes, "\n"))
	}
	if got := read(t, claude); got != damaged {
		t.Errorf("the primary was rewritten:\n%s", got)
	}
}

func TestHandEditedRulesBlockIsBackedUpBeforeItIsOverwritten(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	primary, other := filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(primary, []byte("# rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := syncRegistry(t,
		syncStub{id: "claude", t: adapter.ConfigTargets{RulesFile: primary, RulesStrategy: adapter.ManagedBlock}},
		syncStub{id: "codex", t: adapter.ConfigTargets{RulesFile: other, RulesStrategy: adapter.ManagedBlock}},
	)
	run := func() SyncReport {
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		if err != nil || len(rep.Errs) > 0 {
			t.Fatalf("sync: %v %v", err, rep.Errs)
		}
		return rep
	}
	run()
	data, _ := os.ReadFile(other)
	edited := strings.Replace(string(data), "# rules", "# my edit", 1)
	if err := os.WriteFile(other, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	rep := run()
	if !hasNote(rep, "codex", "edited by hand", "backup") {
		t.Fatalf("no note: %q", rep.Notes)
	}
	var found bool
	_ = filepath.WalkDir(l.BackupsDir(), func(p string, d os.DirEntry, _ error) error {
		if b, err := os.ReadFile(p); err == nil && !d.IsDir() && strings.Contains(string(b), "# my edit") {
			found = true
		}
		return nil
	})
	if !found {
		t.Fatal("the edited file was not backed up")
	}
	if got, _ := os.ReadFile(other); strings.Contains(string(got), "my edit") {
		t.Fatal("block was not restored")
	}
	if again := run(); len(again.Notes) > 0 {
		t.Fatalf("note repeated: %q", again.Notes)
	}
}

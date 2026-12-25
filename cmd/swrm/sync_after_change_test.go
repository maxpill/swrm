// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

const syncHint = "run swrm sync"

func claudePath(parts ...string) string {
	return filepath.Join(append([]string{os.Getenv("CLAUDE_CONFIG_DIR")}, parts...)...)
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// useEditor makes $EDITOR replace the file it is given with body, exiting with code.
func useEditor(t *testing.T, body, code string) {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "body"), body)
	writeTestFile(t, filepath.Join(dir, "ed"), "#!/bin/sh\n/bin/cat '"+filepath.Join(dir, "body")+"' > \"$1\"\nexit "+code+"\n")
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", filepath.Join(dir, "ed"))
}

func TestProfileAddShowsItsSyncsNotes(t *testing.T) {
	profile := profileSyncFixture(t, true)
	t.Setenv("SWRM_BIN", "")
	l := store.Default()
	if err := l.SaveHookPolicy(&hooks.Policy{Rules: []hooks.Rule{{ID: "a", Decision: hooks.Deny, Match: []string{"a*"}}}}); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := capture(t, func() error { return runProfile([]string{"add", "claude@work", "--home", profile}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out+errOut, "hooks not written") {
		t.Errorf("the sync's note is missing:\n%s%s", out, errOut)
	}
}

func TestProfileAddShowsWhatAFailingSyncDid(t *testing.T) {
	profile := profileSyncFixture(t, true)
	writeTestFile(t, filepath.Join(profile, ".claude.json"), "{broken")
	if err := store.Default().EditMCPDefs(t.Context(), func(d *store.MCPDefs) error {
		return d.Set("srv", store.MCPDef{Command: "srv"})
	}); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := capture(t, func() error { return runProfile([]string{"add", "claude@work", "--home", profile}) })
	if err != nil {
		t.Fatalf("a saved profile failed over its sync: %v", err)
	}
	if !strings.Contains(errOut, "mcp") {
		t.Errorf("the error is missing:\n%s", errOut)
	}
	if !strings.Contains(out+errOut, "rules") {
		t.Errorf("what the sync did write is missing:\n%s%s", out, errOut)
	}
}

func TestProfileAddReportsABrokenManifest(t *testing.T) {
	profile := profileSyncFixture(t, true)
	writeTestFile(t, store.Default().ManifestPath(), "[sync]\nauto = true\none_wya = true\n")
	_, errOut, err := capture(t, func() error { return runProfile([]string{"add", "claude@work", "--home", profile}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "one_wya") {
		t.Errorf("a manifest that does not load was skipped silently: %q", errOut)
	}
}

// storeChanges is every command that changes the store, with what it leaves in claude.
func storeChanges(t *testing.T) []struct {
	name  string
	setup func(l store.Layout)
	run   func(l store.Layout) error
	done  func() bool
} {
	t.Helper()
	exists := func(parts ...string) func() bool {
		return func() bool { _, err := os.Stat(claudePath(parts...)); return err == nil }
	}
	holds := func(want string, parts ...string) func() bool {
		return func() bool {
			data, _ := os.ReadFile(claudePath(parts...))
			return strings.Contains(string(data), want)
		}
	}
	item := "---\nname: x\ndescription: d\n---\n\nnew body\n"
	return []struct {
		name  string
		setup func(l store.Layout)
		run   func(l store.Layout) error
		done  func() bool
	}{
		{"mcp add", nil, func(store.Layout) error { return runMCP([]string{"add", "srv", "--cmd", "srv-bin"}) }, holds("srv-bin", "..", ".claude.json")},
		{"model set", nil, func(store.Layout) error { return runModel([]string{"set", "claude", "opus"}) }, holds("opus", "settings.json")},
		{"skill new", nil, func(store.Layout) error { return runSkill([]string{"new", "deploy"}) }, exists("skills", "deploy", "SKILL.md")},
		{"skill edit", func(l store.Layout) { writeTestFile(t, l.SkillPath("deploy"), item) },
			func(store.Layout) error { return runSkill([]string{"edit", "deploy"}) }, exists("skills", "deploy", "SKILL.md")},
		{"command edit", func(l store.Layout) { writeTestFile(t, l.CommandPath("x"), "old\n") },
			func(store.Layout) error { return runItem("command", []string{"edit", "x"}) }, holds("new body", "commands", "x.md")},
		{"agent edit", func(l store.Layout) { writeTestFile(t, l.AgentPath("x"), "old\n") },
			func(store.Layout) error { return runItem("agent", []string{"edit", "x"}) }, holds("new body", "agents", "x.md")},
		{"policy add", nil, func(l store.Layout) error {
			return runPolicy([]string{"add", "--id", "r", "--deny", "--match", "reboot*"})
		}, holds("hook exec", "settings.json")},
		{"policy remove", func(l store.Layout) {
			if err := l.SaveHookPolicy(&hooks.Policy{Rules: []hooks.Rule{
				{ID: "a", Decision: hooks.Deny, Match: []string{"a*"}}, {ID: "b", Decision: hooks.Deny, Match: []string{"b*"}}}}); err != nil {
				t.Fatal(err)
			}
		}, func(store.Layout) error { return runPolicy([]string{"remove", "a"}) }, holds("hook exec", "settings.json")},
		{"config import", func(l store.Layout) {
			writeTestFile(t, l.SkillPath("bundled"), "---\nname: bundled\ndescription: d\n---\nbody\n")
			if err := runConfig([]string{"export", "-o", filepath.Join(l.Root, "..", "bundle.json"), "--yes"}); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(l.SkillDir("bundled")); err != nil {
				t.Fatal(err)
			}
		}, func(l store.Layout) error {
			return runConfig([]string{"import", filepath.Join(l.Root, "..", "bundle.json"), "--yes"})
		}, exists("skills", "bundled", "SKILL.md")},
	}
}

func TestStoreChangesReachTheCLIsWhenAutoSyncIsOn(t *testing.T) {
	for _, tc := range storeChanges(t) {
		t.Run(tc.name, func(t *testing.T) {
			profileSyncFixture(t, true)
			useEditor(t, "---\nname: x\ndescription: d\n---\n\nnew body\n", "0")
			t.Setenv("SWRM_BIN", "/opt/swrm")
			l := store.Default()
			if tc.setup != nil {
				tc.setup(l)
			}
			out, errOut, err := capture(t, func() error { return tc.run(l) })
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if !tc.done() {
				t.Errorf("the change did not reach claude:\n%s%s", out, errOut)
			}
		})
	}
}

func TestStoreChangesHintWithoutTheOptIn(t *testing.T) {
	for _, tc := range storeChanges(t) {
		t.Run(tc.name, func(t *testing.T) {
			profileSyncFixture(t, false)
			useEditor(t, "new body\n", "0")
			t.Setenv("SWRM_BIN", "/opt/swrm")
			l := store.Default()
			if tc.setup != nil {
				tc.setup(l)
			}
			out, errOut, err := capture(t, func() error { return tc.run(l) })
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if tc.done() {
				t.Error("synced without the opt-in")
			}
			if !strings.Contains(out, syncHint) {
				t.Errorf("no hint that the change is not in any CLI yet:\n%s", out)
			}
		})
	}
}

func installFixture(t *testing.T, optIn bool) {
	t.Helper()
	profileSyncFixture(t, optIn)
	addStoreSkill(t, store.Default(), "deploy")
	prev := adapter.All()
	adapter.Reset([]adapter.Adapter{recipeAdapter{Adapter: appRegistry.All()[0], id: "claude", cmd: "true"}})
	t.Cleanup(func() { adapter.Reset(prev) })
	t.Setenv("PATH", os.Getenv("PATH")+":/usr/bin:/bin")
}

func TestInstallGivesTheNewCLIItsConfig(t *testing.T) {
	installFixture(t, true)
	out, errOut, err := capture(t, func() error { return runInstall(false, []string{"claude", "--yes"}) })
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(claudePath("skills", "deploy", "SKILL.md")); err != nil {
		t.Errorf("the installed CLI got no config: %v\n%s", err, out)
	}
}

func TestInstallHintsWithoutTheOptIn(t *testing.T) {
	installFixture(t, false)
	out, errOut, err := capture(t, func() error { return runInstall(false, []string{"claude", "--yes"}) })
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, syncHint) {
		t.Errorf("no hint:\n%s", out)
	}
}

// A sync that dies must not take the health check with it.
func TestDoctorFixPrintsItsTableWhenTheSyncFails(t *testing.T) {
	setup := func(t *testing.T) {
		l, _ := doctorFixFixture(t)
		if _, err := l.Sync(t.Context(), store.SyncOptions{Registry: appRegistry}); err != nil {
			t.Fatal(err)
		}
		addStoreSkill(t, l, "review")
		writeTestFile(t, l.MCPFile(), "[servers.x]\ncommand = \"x\"\nbogus = 1\n")
	}
	t.Run("table", func(t *testing.T) {
		setup(t)
		out, errOut, err := capture(t, func() error { return runDoctor([]string{"--fix"}) })
		if err == nil {
			t.Error("exit 0 over a failed sync")
		}
		if !strings.Contains(out, "review") && !strings.Contains(out, "skills") {
			t.Errorf("no table:\n%s\n%s", out, errOut)
		}
		if !strings.Contains(errOut+err.Error(), "bogus") {
			t.Errorf("the sync's error is missing:\n%s\n%v", errOut, err)
		}
	})
	t.Run("json", func(t *testing.T) {
		setup(t)
		out, _, err := capture(t, func() error { return runDoctor([]string{"--fix", "--json"}) })
		if err == nil {
			t.Error("exit 0 over a failed sync")
		}
		var checks []struct{ Name, Status string }
		if jerr := json.Unmarshal([]byte(out), &checks); jerr != nil || len(checks) == 0 {
			t.Errorf("no JSON: %v\n%s", jerr, out)
		}
	})
}

func TestSyncFlagsOverrideTheOptIn(t *testing.T) {
	linked := func() bool { _, err := os.Stat(claudePath("skills", "deploy")); return err == nil }
	for _, tc := range []struct {
		optIn bool
		flag  string
		want  bool
	}{{true, "--no-sync", false}, {false, "--sync", true}} {
		profileSyncFixture(t, tc.optIn)
		out, errOut, err := capture(t, func() error { return runSkill([]string{"new", "deploy", tc.flag}) })
		if err != nil || linked() != tc.want || strings.Contains(out, syncHint) == tc.want {
			t.Errorf("%s with the opt-in %v: linked %v, err %v\n%s%s", tc.flag, tc.optIn, linked(), err, out, errOut)
		}
	}
}

// An editor that fails saved nothing worth sharing.
func TestAFailedEditorDoesNotSync(t *testing.T) {
	profileSyncFixture(t, true)
	useEditor(t, "half\n", "1")
	writeTestFile(t, store.Default().CommandPath("x"), "old\n")
	if _, _, err := capture(t, func() error { return runItem("command", []string{"edit", "x"}) }); err == nil {
		t.Error("the editor's failure was lost")
	}
	if _, err := os.Stat(claudePath("commands", "x.md")); err == nil {
		t.Error("synced after a failed edit")
	}
}

func TestEditWithoutAnEditorOnlyHints(t *testing.T) {
	profileSyncFixture(t, true)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	writeTestFile(t, store.Default().CommandPath("x"), "old\n")
	out, _, err := capture(t, func() error { return runItem("command", []string{"edit", "x"}) })
	if err != nil || !strings.Contains(out, syncHint) {
		t.Errorf("err %v\n%s", err, out)
	}
	if _, err := os.Stat(claudePath("commands", "x.md")); err == nil {
		t.Error("synced before the user edited anything")
	}
}

func TestSyncErrorsFailTheCommand(t *testing.T) {
	if err := syncErrors(store.SyncReport{}); err != nil {
		t.Errorf("clean report failed: %v", err)
	}
	if err := syncErrors(store.SyncReport{Errs: []error{os.ErrInvalid}}); err == nil {
		t.Error("a report with errors passed")
	}
}

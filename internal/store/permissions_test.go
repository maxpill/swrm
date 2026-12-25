// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

type permHome struct{ fakeSyncAdapter }

func (h permHome) ForHome(home string) adapter.Adapter {
	h.targets = permHomeTargets(h.id, home)
	return h.fakeSyncAdapter
}

func permHomeTargets(id, home string) adapter.ConfigTargets {
	t := adapter.ConfigTargets{RulesFile: filepath.Join(home, "RULES.md")}
	switch id {
	case "claude":
		path := filepath.Join(home, "settings.json")
		t.Hooks = adapter.HooksSpec{ConfigPath: path, Contract: adapter.HooksExitCode,
			Binding: adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse", Matcher: "Bash|Monitor"}}
		t.Permissions = adapter.PermissionsSpec{Path: path, Format: adapter.PermissionsClaude}
	case "codex":
		t.Permissions = adapter.PermissionsSpec{Path: filepath.Join(home, "rules", "swrm.rules"), Format: adapter.PermissionsCodex}
	case "antigravity":
		t.Permissions = adapter.PermissionsSpec{Path: filepath.Join(home, "settings.json"), Format: adapter.PermissionsAgy}
	}
	return t
}

// permFixture is claude (with a profile), codex and antigravity on real files.
type permFixture struct {
	t     *testing.T
	l     Layout
	root  string
	homes []ProfileHome
	reg   adapter.Registry
}

const nativePolicy = `
[[rule]]
id = "wipe"
match = ["wipefs *", "dd *of=/dev/sd*", "mkfs:*"]
decision = "deny"
message = "say \"no\" \\ here"
[[rule]]
id = "push"
match = ["git push -f *", "git push * -f *"]
decision = "ask"
[[rule]]
id = "status"
match = ["git status *"]
decision = "allow"
[[rule]]
id = "re"
match = ["halt.*"]
match_type = "regex"
decision = "deny"
[[rule]]
id = "oc"
match = ["yarn *"]
decision = "deny"
targets = ["opencode"]
`

func newPermFixture(t *testing.T, policy string) *permFixture {
	t.Helper()
	syncEnv(t)
	f := &permFixture{t: t, l: testLayout(t), root: t.TempDir()}
	f.homes = []ProfileHome{{CLI: "claude", Name: "work", Home: filepath.Join(f.root, "claude-work")}}
	var all []adapter.Adapter
	for _, id := range []string{"claude", "codex", "antigravity"} {
		all = append(all, permHome{fakeSyncAdapter{id: id, installed: true, targets: permHomeTargets(id, filepath.Join(f.root, id))}})
	}
	f.reg = adapter.MustNewRegistry(all...)
	f.policy(policy)
	return f
}

func (f *permFixture) policy(body string) { writeFile(f.t, f.l.HookPolicyPath(), body) }
func (f *permFixture) path(parts ...string) string {
	return filepath.Join(append([]string{f.root}, parts...)...)
}

func (f *permFixture) run(dry bool) SyncReport {
	f.t.Helper()
	rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg, SwrmBinary: "/usr/local/bin/swrm", DryRun: dry,
		Homes: func() ([]ProfileHome, error) { return f.homes, nil }})
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

// sync checks the dry run against the real one and that a second sync is quiet.
func (f *permFixture) sync() SyncReport {
	f.t.Helper()
	before := snapshot(f.t, f.root, f.l.Root)
	dry := f.run(true)
	if after := snapshot(f.t, f.root, f.l.Root); !equalTrees(before, after) {
		f.t.Errorf("dry run wrote:\n%s", diffTrees(before, after))
	}
	rep := f.run(false)
	if len(rep.Errs) > 0 {
		f.t.Fatalf("errs: %v", rep.Errs)
	}
	if got, want := normDry(dry.Lines), normDry(rep.Lines); got != want {
		f.t.Errorf("dry run reported\n%s\nreal run did\n%s", got, want)
	}
	if got, want := strings.ReplaceAll(strings.Join(dry.Notes, "\n"), "would be written", "were written"), strings.Join(rep.Notes, "\n"); got != want {
		f.t.Errorf("dry run noted\n%s\nreal run\n%s", got, want)
	}
	if again := f.run(false); again.Changed() || len(again.Errs) > 0 {
		f.t.Errorf("second sync: %q %v", again.Lines, again.Errs)
	}
	return rep
}

func (f *permFixture) lists(path string) map[string][]string {
	f.t.Helper()
	var doc struct {
		Permissions map[string]json.RawMessage `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(read(f.t, path)), &doc); err != nil {
		f.t.Fatal(err)
	}
	out := map[string][]string{}
	for k, raw := range doc.Permissions {
		var list []string
		if json.Unmarshal(raw, &list) == nil {
			out[k] = list
		}
	}
	return out
}

func (f *permFixture) wantLists(path string, want map[string][]string) {
	f.t.Helper()
	got := f.lists(path)
	for _, d := range []string{"deny", "ask", "allow"} {
		if !slices.Equal(got[d], want[d]) {
			f.t.Errorf("%s %s = %q, want %q", filepath.Base(filepath.Dir(path)), d, got[d], want[d])
		}
	}
}

func TestSyncWritesNativePermissions(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	writeFile(t, f.path("antigravity", "settings.json"), `{"model": "m", "permissions": {"allow": ["command(*)"], "deny": ["command(wipefs)"]}}`)
	rep := f.sync()

	claude := map[string][]string{
		"deny":  {"Bash(wipefs *)", "Bash(dd *of=/dev/sd*)"},
		"ask":   {"Bash(git push -f *)", "Bash(git push * -f *)", "Bash(git push * -f)"},
		"allow": {"Bash(git status *)"},
	}
	f.wantLists(f.path("claude", "settings.json"), claude)
	f.wantLists(f.path("claude-work", "settings.json"), claude)
	f.wantLists(f.path("antigravity", "settings.json"), map[string][]string{
		"deny": {"command(wipefs)"}, "ask": {"command(git push -f)"}, "allow": {"command(*)", "command(git status)"},
	})
	want := codexRulesHeader + `
prefix_rule(pattern=["wipefs"], decision="forbidden", justification="say \"no\" \\ here")
prefix_rule(pattern=["git", "push", "-f"], decision="prompt", justification="swrm guard rule push")
`
	if got := read(t, f.path("codex", "rules", "swrm.rules")); got != want {
		t.Errorf("swrm.rules =\n%s\nwant\n%s", got, want)
	}
	notes := strings.Join(rep.Notes, "\n")
	for _, s := range []string{"claude: only the hook enforces — ends in :*, which Claude reads as ` *`: \"mkfs:*\"; regex: re", "3 patterns of wipe, push", "outside its sandbox"} {
		if !strings.Contains(notes, s) {
			t.Errorf("notes lack %q:\n%s", s, notes)
		}
	}
	if strings.Contains(notes, "claude@work: only") {
		t.Errorf("a profile repeats the summary:\n%s", notes)
	}

	f.policy("")
	f.sync()
	f.wantLists(f.path("claude", "settings.json"), nil)
	f.wantLists(f.path("antigravity", "settings.json"), map[string][]string{"allow": {"command(*)"}, "deny": {"command(wipefs)"}})
	if _, err := os.Stat(f.path("codex", "rules", "swrm.rules")); !os.IsNotExist(err) {
		t.Errorf("swrm.rules outlived its rules: %v", err)
	}
}

func TestPermissionsKeepTheUsersOwnEntries(t *testing.T) {
	f := newPermFixture(t, "[[rule]]\nid=\"w\"\nmatch=[\"wipefs *\",\"mdadm *\"]\ndecision=\"deny\"\n")
	path := f.path("claude", "settings.json")
	writeFile(t, path, `{"permissions": {"allow": ["Bash(mdadm *)", "Edit"], "deny": ["Bash(wipefs *)"], "defaultMode": "auto"}}`)
	f.sync()
	f.wantLists(path, map[string][]string{"allow": {"Bash(mdadm *)", "Edit"}, "deny": {"Bash(wipefs *)", "Bash(mdadm *)"}})

	f.policy("[[rule]]\nid=\"w\"\nmatch=[\"mdadm *\"]\ndecision=\"ask\"\n")
	f.sync()
	f.wantLists(path, map[string][]string{"allow": {"Bash(mdadm *)", "Edit"}, "deny": {"Bash(wipefs *)"}, "ask": {"Bash(mdadm *)"}})
	if !strings.Contains(read(t, path), `"defaultMode": "auto"`) {
		t.Error("defaultMode lost")
	}
}

func TestPermissionsTheUserDeletedComeBackWithANote(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	f.sync()
	path := f.path("claude", "settings.json")
	writeFile(t, path, strings.Replace(read(t, path), `"Bash(wipefs *)",`, "", 1))
	if err := os.Remove(f.path("codex", "rules", "swrm.rules")); err != nil {
		t.Fatal(err)
	}
	rep := f.sync()
	notes := strings.Join(rep.Notes, "\n")
	if !strings.Contains(notes, "claude guard rules removed from "+path+" were written back: Bash(wipefs *)") ||
		!strings.Contains(notes, "codex guard rules removed") {
		t.Errorf("notes:\n%s", notes)
	}
	if !slices.Contains(f.lists(path)["deny"], "Bash(wipefs *)") {
		t.Error("the rule did not come back")
	}
	if policy := read(t, f.l.HookPolicyPath()); policy != nativePolicy {
		t.Errorf("the store's policy changed:\n%s", policy)
	}
}

func TestPermissionsForeignAndBrokenFiles(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	mine := "prefix_rule(pattern=[\"ls\"], decision=\"allow\")\n"
	rules, agy, claude := f.path("codex", "rules", "swrm.rules"), f.path("antigravity", "settings.json"), f.path("claude", "settings.json")
	writeFile(t, rules, mine)
	writeFile(t, agy, `{"permissions": {`)
	writeFile(t, claude, `{"permissions": {"deny": "Bash"}}`)
	rep := f.run(false)
	if got := read(t, rules); got != mine {
		t.Errorf("the user's rules file was written:\n%s", got)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), rules+" is not swrm's") {
		t.Errorf("notes: %q", rep.Notes)
	}
	if read(t, agy) != `{"permissions": {` {
		t.Error("a broken file was rewritten")
	}
	if !strings.Contains(read(t, claude), `"deny": "Bash"`) {
		t.Error("a deny that is not a list was rewritten")
	}
	errs := errors.Join(rep.Errs...)
	if errs == nil || !strings.Contains(errs.Error(), "antigravity permissions: parse") || !strings.Contains(errs.Error(), "permissions.deny is not a list") {
		t.Errorf("errs: %v", errs)
	}
}

func TestPermissionsHeldWhileThePolicyIsMissing(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	f.sync()
	before := snapshot(t, f.root)
	// The hook entries gone from the lock: the permissions alone must still hold.
	lock, err := LoadLock(f.l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	lock.Entries = slices.DeleteFunc(lock.Entries, func(e LockEntry) bool { return e.Kind == "hooks" })
	if err := lock.Save(f.l.LockPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.l.HookPolicyPath()); err != nil {
		t.Fatal(err)
	}
	if rep := f.run(false); len(rep.Errs) == 0 {
		t.Error("a missing policy was not reported")
	}
	if after := snapshot(t, f.root); !equalTrees(before, after) {
		t.Errorf("changed:\n%s", diffTrees(before, after))
	}
}

func TestProfileGetsTheUsersPermissionsBesideSwrms(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	f.sync() // the profile holds only swrm's rules
	def, work := f.path("claude", "settings.json"), f.path("claude-work", "settings.json")
	data := strings.Replace(read(t, def), `"allow": [`, `"defaultMode": "plan", "allow": ["Edit", `, 1)
	data = strings.Replace(data, `"deny": [`, `"deny": ["Bash(mine *)", `, 1)
	writeFile(t, def, data)
	rep := f.sync()
	got := f.lists(work)
	if !slices.Contains(got["allow"], "Edit") || !slices.Contains(got["deny"], "Bash(mine *)") || !strings.Contains(read(t, work), `"plan"`) {
		t.Errorf("the user's permissions did not reach the profile: %q", got)
	}
	if strings.Contains(strings.Join(rep.Notes, "\n"), "written back") {
		t.Errorf("notes: %q", rep.Notes)
	}

	f.policy("")
	f.sync()
	want := map[string][]string{"allow": {"Edit"}, "deny": {"Bash(mine *)"}}
	f.wantLists(def, want)
	f.wantLists(work, want)
}

func TestAnInterruptedPermissionsWriteStaysSwrms(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	path := f.path("claude", "settings.json")
	beforeVendorWrite = func(p string) {
		if data, err := os.ReadFile(path); err == nil && p == path && strings.Contains(string(data), "hook exec") {
			panic("killed")
		}
	}
	func() {
		defer func() { beforeVendorWrite = nil; _ = recover() }()
		f.run(false)
	}()
	lock, err := LoadLock(f.l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Baseline("claude", permissionsKind, path)) != 6 {
		t.Errorf("baseline = %v", lock.Baseline("claude", permissionsKind, path))
	}
}

func TestPermissionsLeaveARacingWriteAlone(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	f.sync()
	f.policy(nativePolicy + "[[rule]]\nid=\"new\"\nmatch=[\"mdadm *\"]\ndecision=\"deny\"\n")
	path, n := f.path("claude", "settings.json"), 0
	beforeVendorWrite = func(p string) {
		if p == path {
			n++
			writeFile(t, path, strings.Replace(read(t, path), "{", "{\"n\": \""+strings.Repeat("x", n)+"\", ", 1))
		}
	}
	rep := f.run(false)
	beforeVendorWrite = nil
	if len(rep.Errs) > 0 || !strings.Contains(strings.Join(rep.Notes, "\n"), "left for the next sync") {
		t.Errorf("errs %v notes %q", rep.Errs, rep.Notes)
	}
	f.policy(nativePolicy)
}

func TestPermissionMapPutsAllowsFirst(t *testing.T) {
	policy := "[[rule]]\nid=\"a\"\nmatch=[\"ls *\",\"cat *\",\"mine *\",\"git status *\"]\ndecision=\"allow\"\n[[rule]]\nid=\"d\"\nmatch=[\"rm *\"]\ndecision=\"deny\"\n"
	for name, c := range map[string]struct {
		file string
		want []string
	}{
		"after a leading star": {`{"permission":{"bash":{"*":"ask","cat *":"deny","l*":"deny","mine *":"allow"}}}`,
			[]string{"*=ask", "ls *=allow", "git status *=allow", "cat *=deny", "l*=deny", "mine *=allow", "rm *=deny"}},
		"without one": {`{"permission":{"bash":{"git *":"ask","cat *":"deny","mine *":"allow"}}}`,
			[]string{"ls *=allow", "git status *=allow", "git *=ask", "cat *=deny", "mine *=allow", "rm *=deny"}},
	} {
		t.Run(name, func(t *testing.T) {
			syncEnv(t)
			l := testLayout(t)
			tgt := permTarget(t, l, policy, c.file)
			reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "opencode", installed: true, targets: tgt})
			sync := func() SyncReport {
				rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
				if err != nil || len(rep.Errs) > 0 {
					t.Fatal(err, rep.Errs)
				}
				return rep
			}
			rep := sync()
			if got := bashOrder(t, tgt.Hooks.ConfigPath); !slices.Equal(got, c.want) {
				t.Errorf("permission.bash = %q, want %q", got, c.want)
			}
			if !strings.Contains(strings.Join(rep.Notes, "\n"), `"cat *" is deny by hand, not the policy's allow`) {
				t.Errorf("notes: %q", rep.Notes)
			}
			if again := sync(); len(again.Lines) > 0 {
				t.Errorf("second sync: %q", again.Lines)
			}
			writeFile(t, tgt.Hooks.ConfigPath, strings.Replace(read(t, tgt.Hooks.ConfigPath), `"ls *": "allow",`, "", 1))
			if rep := sync(); !strings.Contains(strings.Join(rep.Notes, "\n"), "written back: ls *") {
				t.Errorf("notes: %q", rep.Notes)
			}
			writeFile(t, l.HookPolicyPath(), "[[rule]]\nid=\"d\"\nmatch=[\"rm *\"]\ndecision=\"deny\"\n")
			sync()
			got := bashOrder(t, tgt.Hooks.ConfigPath)
			if slices.Contains(got, "ls *=allow") || !slices.Contains(got, "mine *=allow") {
				t.Errorf("after the rule went: %q", got)
			}
		})
	}
}

func TestAProfileKeepsSwrmsRulesWhenItGetsAnotherSetting(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	def, work := f.path("claude", "settings.json"), f.path("claude-work", "settings.json")
	writeFile(t, def, `{"permissions": {"allow": ["Edit"]}}`)
	writeFile(t, work, `{"permissions": {"allow": ["Read"]}}`)
	f.sync()
	want := f.lists(work)
	writeFile(t, def, strings.Replace(read(t, def), `{`, `{"theme": "dark",`, 1))
	rep := f.sync()
	if notes := strings.Join(rep.Notes, "\n"); strings.Contains(notes, "written back") {
		t.Errorf("notes: %q", rep.Notes)
	}
	if !strings.Contains(read(t, work), `"theme"`) {
		t.Error("the setting did not reach the profile")
	}
	f.wantLists(work, want)
}

func TestPermissionsStaySwrmsWhileTheirTargetIsAway(t *testing.T) {
	for _, away := range []string{"profile", "cli"} {
		t.Run(away, func(t *testing.T) {
			f := newPermFixture(t, nativePolicy)
			f.sync()
			reg, homes := f.reg, f.homes
			f.homes = nil
			if away == "cli" {
				var all []adapter.Adapter
				for _, a := range reg.All() {
					h := a.(permHome)
					h.installed = h.id != "claude"
					all = append(all, h)
				}
				f.reg = adapter.MustNewRegistry(all...)
			}
			f.run(false)
			f.reg, f.homes = reg, homes
			f.run(false)
			f.policy("")
			f.run(false)
			for _, home := range []string{"claude", "claude-work"} {
				if got := f.lists(f.path(home, "settings.json")); len(got) > 0 {
					t.Errorf("%s keeps %v", home, got)
				}
			}
		})
	}
}

func TestAHeldPolicyKeepsAProfilesRules(t *testing.T) {
	for name, breakIt := range map[string]func(*permFixture) error{
		"missing":  func(f *permFixture) error { return os.Remove(f.l.HookPolicyPath()) },
		"unparsed": func(f *permFixture) error { return os.WriteFile(f.l.HookPolicyPath(), []byte("[[rules]]\n"), 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPermFixture(t, nativePolicy)
			f.sync()
			def, work := f.path("claude", "settings.json"), f.path("claude-work", "settings.json")
			want := f.lists(work)
			writeFile(t, def, strings.Replace(read(t, def), `"allow": [`, `"allow": ["Edit",`, 1))
			if err := breakIt(f); err != nil {
				t.Fatal(err)
			}
			f.run(false)
			f.wantLists(work, want)
		})
	}
}

func TestEmptyPermissionsCountAsNone(t *testing.T) {
	for _, home := range []string{"claude", "claude-work"} {
		f := newPermFixture(t, nativePolicy)
		writeFile(t, f.path("claude", "settings.json"), `{"permissions": {"allow": ["Edit"]}}`)
		writeFile(t, f.path(home, "settings.json"), `{"permissions": {}}`)
		f.sync() // checks the dry run and a second sync
		if got := f.lists(f.path("claude-work", "settings.json"))["allow"]; home == "claude-work" && !slices.Contains(got, "Edit") {
			t.Errorf("the default home's permissions did not reach the profile: %q", got)
		}
	}
}

func TestPermissionDiffHidesSecretsInCommands(t *testing.T) {
	f := newPermFixture(t, nativePolicy)
	writeFile(t, f.path("claude", "settings.json"), `{"permissions":{"allow":[
		"Bash(curl -H \"Authorization: Bearer LEAKabcd1234\" https://x.io)",
		"Bash(ACME_API_KEY=LEAKefgh5678 node x.js)",
		"Bash(tool --token LEAKijkl9012 run)",
		"Bash(curl https://x.io/a?token=LEAKmnop3456&b=1)",
		"Bash(git log --format=short)",
		"Bash(node $ACME_API_KEY)"]}}`)
	rep := f.run(true)
	var text string
	for _, d := range rep.Diffs {
		text += d.Text
	}
	if strings.Contains(text, "LEAK") {
		t.Errorf("a secret is printed:\n%s", text)
	}
	if !strings.Contains(text, "git log --format=short") {
		t.Errorf("a plain rule was hidden:\n%s", text)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func permTarget(t *testing.T, l Layout, policy, file string) adapter.ConfigTargets {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(l.HookPolicyPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.HookPolicyPath(), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "opencode.json")
	if file != "" {
		if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: path, Contract: adapter.HooksPermissionMap}}
}

// bashOrder is permission.bash as "key=value" in document order.
func bashOrder(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	order, err := readKeyOrder(dec)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permission struct {
			Bash map[string]string `json:"bash"`
		} `json:"permission"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range order.sub["permission"].sub["bash"].keys {
		out = append(out, k+"="+doc.Permission.Bash[k])
	}
	return out
}

const permPolicy = `
[[rule]]
id = "rm"
match = ["rm *", "pip install*"]
decision = "deny"
[[rule]]
id = "push"
match = ["git push *"]
decision = "ask"
[[rule]]
id = "ls"
match = ["ls *"]
decision = "allow"
`

func TestPermissionMapTakesOverTheHandCopyAndRunsLast(t *testing.T) {
	l := testLayout(t)
	tgt := permTarget(t, l, permPolicy, `{"$schema":"s","permission":{"edit":"allow","bash":{"*":"allow","pip install*":"deny","flutter":"deny","rm *":"deny"}},"mcp":{}}`)
	path := tgt.Hooks.ConfigPath

	dry, err := l.SyncPermissionMap("opencode", tgt, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := l.SyncPermissionMap("opencode", tgt, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.Changed || !r.Changed || dry.Payload != r.Payload || !reflect.DeepEqual(dry.Notes, r.Notes) {
		t.Fatalf("dry run %+v differs from the real run %+v", dry, r)
	}
	want := []string{"*=allow", "ls *=allow", "flutter=deny", "git push *=ask", "rm *=deny", "pip install*=deny"}
	if got := bashOrder(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("permission.bash = %v, want %v", got, want)
	}
	data, _ := os.ReadFile(path)
	if s := string(data); strings.Index(s, `"$schema"`) > strings.Index(s, `"permission"`) || strings.Index(s, `"edit"`) > strings.Index(s, `"bash"`) {
		t.Errorf("document key order changed:\n%s", s)
	}
	if len(r.Items) != 4 || r.Items["ls *"].Fingerprint != "allow" || r.Items["rm *"].Fingerprint != "deny" || r.Items["git push *"].Fingerprint != "ask" {
		t.Errorf("items = %v", r.Items)
	}

	again, err := l.SyncPermissionMap("opencode", tgt, r.Items, false)
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed || len(again.Notes) != 0 {
		t.Errorf("second sync changed=%v notes=%v, want a no-op", again.Changed, again.Notes)
	}
}

func TestPermissionMapMovesItsRunBackToTheEnd(t *testing.T) {
	l := testLayout(t)
	tgt := permTarget(t, l, permPolicy, `{"permission":{"bash":{"*":"allow","git push *":"ask","rm *":"deny","pip install*":"deny","ls *":"allow"}}}`)
	base := map[string]LockItem{"git push *": {Fingerprint: "ask"}, "rm *": {Fingerprint: "deny"}, "pip install*": {Fingerprint: "deny"}}
	r, err := l.SyncPermissionMap("opencode", tgt, base, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"*=allow", "ls *=allow", "git push *=ask", "rm *=deny", "pip install*=deny"}
	if got := bashOrder(t, tgt.Hooks.ConfigPath); !r.Changed || !reflect.DeepEqual(got, want) {
		t.Errorf("changed=%v permission.bash = %v, want %v", r.Changed, got, want)
	}
}

func TestPermissionMapLeavesHandEditsAndDropsRemovedRules(t *testing.T) {
	l := testLayout(t)
	policy := "[[rule]]\nid = \"rm\"\nmatch = [\"rm *\"]\ndecision = \"deny\"\n"
	tgt := permTarget(t, l, policy, `{"permission":{"bash":{"*":"allow","rm *":"ask","pip install*":"deny","curl *":"deny"}}}`)
	base := map[string]LockItem{"rm *": {Fingerprint: "deny"}, "pip install*": {Fingerprint: "deny"}}
	r, err := l.SyncPermissionMap("opencode", tgt, base, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"*=allow", "rm *=ask", "curl *=deny"}
	if got := bashOrder(t, tgt.Hooks.ConfigPath); !reflect.DeepEqual(got, want) {
		t.Errorf("permission.bash = %v, want %v", got, want)
	}
	if len(r.Items) != 0 || r.Payload != "" {
		t.Errorf("items = %v payload = %q, want nothing owned", r.Items, r.Payload)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], `"rm *" is ask by hand`) {
		t.Errorf("notes = %v", r.Notes)
	}
}

func TestPermissionMapShapes(t *testing.T) {
	policy := "[[rule]]\nid = \"rm\"\nmatch = [\"rm *\"]\ndecision = \"deny\"\n[[rule]]\nid = \"re\"\nmatch = [\"^x$\"]\nmatch_type = \"regex\"\ndecision = \"deny\"\n"
	cases := []struct {
		name, file string
		want       []string
		notes      []string
	}{
		{"string bash keeps its meaning under *", `{"permission":{"bash":"ask"}}`, []string{"*=ask", "rm *=deny"}, []string{"regex"}},
		{"missing file gets only the run", ``, []string{"rm *=deny"}, []string{"regex"}},
		{"permission not an object is left alone", `{"permission":"allow"}`, nil, []string{"regex", "not an object"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := testLayout(t)
			tgt := permTarget(t, l, policy, c.file)
			r, err := l.SyncPermissionMap("opencode", tgt, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if c.want == nil {
				if r.Changed {
					t.Error("changed a file it cannot carry the guard into")
				}
			} else if got := bashOrder(t, tgt.Hooks.ConfigPath); !reflect.DeepEqual(got, c.want) {
				t.Errorf("permission.bash = %v, want %v", got, c.want)
			}
			if len(r.Notes) != len(c.notes) {
				t.Fatalf("notes = %v, want %d", r.Notes, len(c.notes))
			}
			for i, n := range c.notes {
				if !strings.Contains(r.Notes[i], n) {
					t.Errorf("note %q lacks %q", r.Notes[i], n)
				}
			}
		})
	}
}

func TestSyncCarriesTheGuardIntoAPermissionMap(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	tgt := permTarget(t, l, permPolicy, `{"permission":{"bash":{"*":"allow","rm *":"deny"}}}`)
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "opencode", installed: true, targets: tgt})
	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Lines, "\n"), "(permission.bash)") {
		t.Fatalf("first sync lines = %v", rep.Lines)
	}
	if strings.Contains(strings.Join(rep.Notes, "\n"), "not enforced in opencode") {
		t.Errorf("notes still say the guard is not enforced: %v", rep.Notes)
	}
	rep, err = l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Lines) != 0 {
		t.Errorf("second sync lines = %v, want none", rep.Lines)
	}
}

func TestSkillBuiltIntoTheCLIIsNotLinkedOrPulledBackAsADeletion(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	for _, name := range []string{"skill-creator", "mine"} {
		if _, err := l.CreateSkill(name, ""); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	skills := filepath.Join(root, "agents", "skills")
	system := filepath.Join(root, "codex", "skills", ".system", "skill-creator")
	if err := os.MkdirAll(system, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(system, "SKILL.md"), []byte("---\nname: skill-creator\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skills, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(l.SkillDir("skill-creator"), filepath.Join(skills, "skill-creator")); err != nil {
		t.Fatal(err)
	}
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{
		SkillsDir: skills, BuiltinSkillsDir: filepath.Dir(system)}})
	// The baseline as an older swrm left it, with the built-in's link recorded.
	lock := &Lock{}
	lock.SetBaseline("codex", "skills", skills, map[string]LockItem{"skill-creator": {Fingerprint: l.skillFingerprint("skill-creator")}})
	if err := lock.Save(l.LockPath()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(rep.Notes, "\n"), "is built into codex") {
			t.Errorf("notes lack the built-in hold: %v", rep.Notes)
		}
	}
	if _, err := os.Lstat(filepath.Join(skills, "skill-creator")); !os.IsNotExist(err) {
		t.Error("swrm's link to a skill the CLI bundles is still there")
	}
	if _, err := os.Stat(filepath.Join(skills, "mine", "SKILL.md")); err != nil {
		t.Errorf("an ordinary skill was not linked: %v", err)
	}
	// A sync that unlinked it and died before saving the baseline.
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	base := lock.Baseline("codex", "skills", skills)
	base["skill-creator"] = LockItem{Fingerprint: l.skillFingerprint("skill-creator")}
	lock.SetBaseline("codex", "skills", skills, base)
	if err := lock.Save(l.LockPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.SkillPath("skill-creator")); err != nil {
		t.Errorf("the held skill was pulled back as a deletion from the store: %v", err)
	}
}

// OpenCode 2's ordered `permissions` list takes precedence over the legacy
// permission.bash map swrm writes, so the guard there may not hold.
func TestPermissionMapNotesAnOpenCode2PermissionsList(t *testing.T) {
	l := testLayout(t)
	tg := permTarget(t, l, permPolicy, `{"permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`)
	r, err := l.SyncPermissionMap("opencode", tg, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Shadowed || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "`permissions`") }) {
		t.Errorf("shadowed = %v, notes = %q", r.Shadowed, r.Notes)
	}
	plain := permTarget(t, l, permPolicy, `{"permission":{"bash":{"*":"allow"}}}`)
	if r, err := l.SyncPermissionMap("opencode", plain, nil, false); err != nil || r.Shadowed {
		t.Errorf("a legacy-only config: shadowed = %v, err = %v", r.Shadowed, err)
	}
}

// A number beyond float64 elsewhere in opencode.json must not stop the key-order read, or permission.bash is re-sorted
// and last-match-wins can turn a deny into an allow.
func TestPermissionMapKeepsTheOrderBesideAHugeNumber(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	tgt := permTarget(t, l, `[[rule]]
id = "rm"
match = ["rm -rf *"]
decision = "deny"
`, `{"x": 1e400, "permission": {"bash": {"curl localhost*": "allow", "curl *": "deny"}}}`)
	reg := adapter.MustNewRegistry(fakeSyncAdapter{id: "opencode", installed: true, targets: tgt})
	if rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg}); err != nil || len(rep.Errs) > 0 {
		t.Fatal(err, rep.Errs)
	}
	got := bashOrder(t, tgt.Hooks.ConfigPath)
	want := []string{"curl localhost*=allow", "curl *=deny", "rm -rf *=deny"}
	if !slices.Equal(got, want) {
		t.Errorf("permission.bash = %v, want %v", got, want)
	}
	if data, _ := os.ReadFile(tgt.Hooks.ConfigPath); !strings.Contains(string(data), "1e400") {
		t.Errorf("the number was rewritten:\n%s", data)
	}
}

func TestPermissionMapAllowNeverOpensAClosedShell(t *testing.T) {
	const allow = "[[rule]]\nid=\"git\"\nmatch=[\"git *\"]\ndecision=\"allow\"\n"
	const regex = "[[rule]]\nid=\"force\"\nmatch=[\"git push.*--force.*\"]\nmatch_type=\"regex\"\ndecision=\"deny\"\n"
	for name, c := range map[string]struct {
		policy, file string
		written      bool
	}{
		"bash asks":               {allow, `{"permission":{"bash":{"*":"ask"}}}`, true},
		"bash is denied":          {allow, `{"permission":{"bash":"deny"}}`, false},
		"star is denied":          {allow, `{"permission":{"bash":{"ls":"allow","*":"deny"}}}`, false},
		"every tool is denied":    {allow, `{"permission":{"*":"deny"}}`, false},
		"a regex is not enforced": {allow + regex, `{"permission":{"bash":{"*":"ask"}}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			l := testLayout(t)
			tgt := permTarget(t, l, c.policy, c.file)
			r, err := l.SyncPermissionMap("opencode", tgt, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(read(t, tgt.Hooks.ConfigPath), "git *"); got != c.written || (!c.written && len(r.Notes) == 0) {
				t.Errorf("allow written: %v, want %v; notes %q", got, c.written, r.Notes)
			}
		})
	}
}

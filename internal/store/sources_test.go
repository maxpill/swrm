// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store/hooks"
)

// snapshotTree records every path under root with its content or link target.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		switch {
		case d.Type()&os.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			out[p] = "-> " + to
		case d.IsDir():
			out[p] = "dir"
		default:
			b, _ := os.ReadFile(p)
			out[p] = string(b)
		}
		return nil
	})
	return out
}

// A store source that is gone while the lock holds its kind is unknown: nothing
// is removed from any CLI, the sync reports an error, and a fresh install is quiet.
func TestMissingStoreSourceRemovesNothing(t *testing.T) {
	sources := []struct {
		name string
		path func(f *itemsFixture) string
	}{
		{"policy", func(f *itemsFixture) string { return f.l.HookPolicyPath() }},
		{"policy dir", func(f *itemsFixture) string { return filepath.Dir(f.l.HookPolicyPath()) }},
		{"servers", func(f *itemsFixture) string { return f.l.MCPFile() }},
		{"skills", func(f *itemsFixture) string { return f.l.SkillsDir() }},
		{"commands", func(f *itemsFixture) string { return f.l.CommandsDir() }},
		{"agents", func(f *itemsFixture) string { return f.l.AgentsDir() }},
	}
	for _, src := range sources {
		for _, mode := range []string{"missing", "dangling"} {
			t.Run(src.name+"/"+mode, func(t *testing.T) {
				f := newItemsFixture(t)
				writeFile(t, f.l.HookPolicyPath(), "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
				writeFile(t, f.l.MCPFile(), "[servers.srv]\ncommand = \"x\"\n")
				writeFile(t, f.l.SkillPath("ss"), "---\nname: ss\ndescription: s\n---\nbody\n")
				writeFile(t, f.l.CommandPath("cc"), "---\ndescription: c\n---\nbody\n")
				writeFile(t, f.l.AgentPath("aa"), "---\nname: aa\ndescription: a\n---\nbody\n")
				run := func() SyncReport {
					rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg, SwrmBinary: "/usr/local/bin/swrm"})
					if err != nil {
						t.Fatal(err)
					}
					return rep
				}
				if rep := run(); len(rep.Errs) > 0 {
					t.Fatalf("healthy sync: %v", rep.Errs)
				}
				before := snapshotTree(t, f.root)

				p := src.path(f)
				if err := os.RemoveAll(p); err != nil {
					t.Fatal(err)
				}
				if mode == "dangling" {
					if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), p); err != nil {
						t.Fatal(err)
					}
				}
				// Every caller of Sync runs Init first.
				if err := f.l.Init(); err != nil {
					t.Fatal(err)
				}
				rep := run()
				if len(rep.Errs) == 0 {
					t.Error("no error reported for a missing store source")
				}
				if after := snapshotTree(t, f.root); !equalTrees(before, after) {
					t.Errorf("CLI files changed:\n%s", diffTrees(before, after))
				}
				// An empty source is not a missing one.
				if err := os.RemoveAll(p); err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(p, ".toml") {
					writeFile(t, p, "")
				} else if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
				if problems := f.l.SourceProblems(mustLock(t, f.l)); src.name != "policy dir" && len(problems) > 0 {
					t.Errorf("an existing empty source is a problem: %v", problems)
				}
			})
		}
	}
}

func mustLock(t *testing.T, l Layout) *Lock {
	t.Helper()
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func equalTrees(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func diffTrees(a, b map[string]string) string {
	var out []string
	for k, v := range a {
		if bv, ok := b[k]; !ok {
			out = append(out, "removed "+k)
		} else if bv != v {
			out = append(out, "changed "+k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, "added "+k)
		}
	}
	return strings.Join(out, "\n")
}

func TestFreshInstallHasNoSourceProblems(t *testing.T) {
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	if p := l.SourceProblems(&Lock{}); len(p) > 0 {
		t.Errorf("fresh install: %v", p)
	}
}

// The plugins dir is derived: a missing one is rebuilt, not reported.
func TestMissingPluginsDirIsRebuilt(t *testing.T) {
	f := newItemsFixture(t)
	f.sync(SyncOptions{})
	before, links := snapshotTree(t, f.root), snapshotTree(t, f.l.PluginsDir())
	if len(links) < 2 {
		t.Fatalf("the fixture links no plugin: %v", links)
	}
	if err := os.RemoveAll(f.l.PluginsDir()); err != nil {
		t.Fatal(err)
	}
	if rep := f.sync(SyncOptions{}); len(rep.Errs) > 0 {
		t.Errorf("errors: %v", rep.Errs)
	}
	if after := snapshotTree(t, f.root); !equalTrees(before, after) {
		t.Errorf("CLI files changed:\n%s", diffTrees(before, after))
	}
	if after := snapshotTree(t, f.l.PluginsDir()); !equalTrees(links, after) {
		t.Errorf("links not rebuilt:\n%s", diffTrees(links, after))
	}
}

// One item written into a missing source would make the next sync read every
// other one as deleted.
func TestAuthoringRefusesAMissingSource(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.HookPolicyPath(), "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	writeFile(t, f.l.MCPFile(), "[servers.srv]\ncommand = \"x\"\n")
	writeFile(t, f.l.SkillPath("ss"), "---\nname: ss\ndescription: s\n---\nbody\n")
	f.sync(SyncOptions{SwrmBinary: "/usr/local/bin/swrm"})
	policy, err := hooks.Load(f.l.HookPolicyPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f.l.HookPolicyPath(), f.l.MCPFile(), f.l.SkillsDir()} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	_, skillErr := f.l.CreateSkill("other", "")
	for name, err := range map[string]error{
		"skill": skillErr,
		"mcp": f.l.EditMCPDefs(context.Background(), func(d *MCPDefs) error {
			d.Servers["other"] = MCPDef{Command: "y"}
			return nil
		}),
		"policy": f.l.SaveHookPolicy(policy),
	} {
		var gone SourceProblem
		if !errors.As(err, &gone) {
			t.Errorf("%s written into a missing source: err = %v", name, err)
		}
	}
	for _, p := range []string{f.l.HookPolicyPath(), f.l.MCPFile(), f.l.SkillsDir()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was created", p)
		}
	}
}

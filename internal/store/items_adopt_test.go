// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestSharedClaudeAgentNamesTheToolsOthersLose(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, filepath.Join(f.claude, "agents", "reader.md"), readerAgent)
	rep := f.dryThenReal()
	if !hasNote(rep, "reader", "claude", "without tools") {
		t.Errorf("no note:\n%s", strings.Join(rep.Notes, "\n"))
	}
	if !strings.Contains(read(t, filepath.Join(f.claude, "agents", "reader.md")), "tools: Read, Grep") {
		t.Error("claude lost its own tools")
	}
}

func TestDryRunReportsTheLegacySkillLink(t *testing.T) {
	syncEnv(t)
	f := &itemsFixture{t: t, l: testLayout(t), root: t.TempDir()}
	legacy := filepath.Join(f.root, "codex", "skills")
	f.reg = syncRegistry(t, syncStub{id: "codex", t: adapter.ConfigTargets{
		SkillsDir: filepath.Join(f.root, "agents", "skills"), LegacySkillsDirs: []string{legacy},
	}})
	writeFile(t, filepath.Join(legacy, "old", "SKILL.md"), "---\nname: old\ndescription: o\n---\nO\n")
	rep := f.dryThenReal()
	if !hasLine(rep.Lines, "old", "unlinked", legacy) {
		t.Errorf("lines: %q", rep.Lines)
	}
}

func TestJunkFilesAreNotASkillEdit(t *testing.T) {
	junk := func(t *testing.T, dir string) {
		writeFile(t, filepath.Join(dir, ".DS_Store"), "finder")
		writeFile(t, filepath.Join(dir, "__pycache__", "a.pyc"), "bytes")
	}
	t.Run("a deletion still counts", func(t *testing.T) {
		w := newTwoWay(t, nil, "alpha", "beta")
		junk(t, w.l.SkillDir("alpha"))
		if err := os.Remove(filepath.Join(w.skillA, "alpha")); err != nil {
			t.Fatal(err)
		}
		w.dryThenReal()
		if exists(w.l.SkillDir("alpha")) {
			t.Error("Finder's and Python's files read as an edit")
		}
	})
	t.Run("a baseline from before the filter still matches", func(t *testing.T) {
		w := newTwoWay(t, nil, "alpha", "beta")
		junk(t, w.l.SkillDir("alpha"))
		lock := mustLock(t, w.l)
		old := lock.Baseline("claude", "skills", w.skillA)
		old["alpha"] = LockItem{Fingerprint: fingerprintAll(t, w.l.SkillDir("alpha"))}
		if err := lock.Save(w.l.LockPath()); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(w.skillA, "alpha")); err != nil {
			t.Fatal(err)
		}
		w.sync(SyncOptions{})
		if exists(w.l.SkillDir("alpha")) {
			t.Error("an upgrade turned the old baseline into an edit")
		}
	})
	t.Run("a copy with junk is identical", func(t *testing.T) {
		w := newTwoWay(t, nil, "alpha")
		own := filepath.Join(w.skillA, "alpha")
		if err := os.Remove(own); err != nil {
			t.Fatal(err)
		}
		if err := copyDir(w.l.SkillDir("alpha"), own); err != nil {
			t.Fatal(err)
		}
		junk(t, own)
		rep := w.sync(SyncOptions{})
		if owned, _ := w.l.ownsLink(own); !owned {
			t.Errorf("not taken over: %q %q", rep.Lines, rep.Notes)
		}
	})
}

func TestMissingFinalNewlineDoesNotBlockTakeOver(t *testing.T) {
	t.Run("same file as the store's", func(t *testing.T) {
		f := newItemsFixture(t)
		writeFile(t, f.l.CommandPath("bare"), "Bare")
		p := filepath.Join(f.claude, "commands", "bare.md")
		writeFile(t, p, "Bare")
		f.dryThenReal()
		if !isManaged(read(t, p)) {
			t.Error("identical file not taken over")
		}
	})
	t.Run("adopted agent", func(t *testing.T) {
		f := newItemsFixture(t)
		p := filepath.Join(f.codex, "agents", "bare.toml")
		writeFile(t, p, "name = \"bare\"\ndescription = \"b\"\ndeveloper_instructions = \"Go.\\n\"")
		f.dryThenReal()
		if !isManaged(read(t, p)) {
			t.Error("agent without a final newline stayed foreign")
		}
	})
}

// fingerprintAll is the fingerprint an older swrm recorded: every file counts.
func fingerprintAll(t *testing.T, dir string) string {
	t.Helper()
	var newest time.Time
	var size int64
	if err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d-%d", newest.UnixNano(), size)
}

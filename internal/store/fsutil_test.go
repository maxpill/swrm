// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupSameBasenameSameSecondKeepsBoth(t *testing.T) {
	root := t.TempDir()
	bdir := filepath.Join(root, "backups")
	var saved []string
	for _, name := range []string{"a", "b", "c"} {
		p := filepath.Join(root, name, "AGENTS.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("content-"+name), 0o644); err != nil {
			t.Fatal(err)
		}
		dst, err := backup(bdir, p)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, dst)
	}
	for i, name := range []string{"a", "b", "c"} {
		got, err := os.ReadFile(saved[i])
		if err != nil || string(got) != "content-"+name {
			t.Errorf("backup %d = %q, %v; want content-%s", i, got, err, name)
		}
	}
}

func TestBackupIsPrivate(t *testing.T) {
	root := t.TempDir()
	bdir := filepath.Join(root, "state", "backups")
	src := filepath.Join(root, "cfg.json")
	if err := os.WriteFile(src, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "skilldir")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "f"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{src, dir} {
		dst, err := backup(bdir, p)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{bdir, filepath.Dir(dst)} {
			if st, _ := os.Stat(q); st.Mode().Perm() != 0o700 {
				t.Errorf("%s mode %o, want 700", q, st.Mode().Perm())
			}
		}
		if p == src {
			if st, _ := os.Stat(dst); st.Mode().Perm() != 0o600 {
				t.Errorf("file backup mode %o, want 600", st.Mode().Perm())
			}
		} else {
			if st, _ := os.Stat(filepath.Join(dst, "sub")); st.Mode().Perm() != 0o700 {
				t.Errorf("dir backup subdir mode %o, want 700", st.Mode().Perm())
			}
			if st, _ := os.Stat(filepath.Join(dst, "sub", "f")); st.Mode().Perm() != 0o600 {
				t.Errorf("dir backup file mode %o, want 600", st.Mode().Perm())
			}
		}
	}
}

func TestCopyTreeKeepsTheExecBit(t *testing.T) {
	src := filepath.Join(t.TempDir(), "skill")
	if err := os.MkdirAll(filepath.Join(src, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "scripts", "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := copyDir(src, dst); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dst, "scripts", "run.sh")); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode %v, %v; want 0755", st.Mode(), err)
	}
	if st, _ := os.Stat(filepath.Join(dst, "SKILL.md")); st.Mode().Perm() != 0o644 {
		t.Errorf("SKILL.md mode %v; want 0644", st.Mode())
	}
}

func TestCopyTreeStopsAtASymlinkLoop(t *testing.T) {
	src := filepath.Join(t.TempDir(), "skill")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("..", filepath.Join(src, "sub", "up")); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(src, filepath.Join(t.TempDir(), "copy"), false); err != nil {
		t.Fatalf("copy of a looping skill: %v", err)
	}
}

func TestRemoveSkillBacksUpPrivately(t *testing.T) {
	l := testLayout(t)
	if err := os.MkdirAll(l.SkillDir("demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.SkillDir("demo"), "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest, err := l.RemoveSkill("demo")
	if err != nil {
		t.Fatal(err)
	}
	stamp := filepath.Dir(filepath.Dir(dest))
	for _, d := range []string{l.BackupsDir(), stamp, filepath.Dir(dest)} {
		if st, err := os.Stat(d); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("%s mode %v, %v; want 0700", d, st.Mode(), err)
		}
	}
	if _, err := time.ParseInLocation("20060102-150405", filepath.Base(stamp), time.Local); err != nil {
		t.Errorf("backup stamp %q is not the local-time stamp pruneBackups reads", filepath.Base(stamp))
	}
}

func TestInitToleratesDanglingSymlinkedDir(t *testing.T) {
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	if err := os.MkdirAll(l.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing-memory"), l.MemoryDir()); err != nil {
		t.Fatal(err)
	}
	if err := l.Init(); err != nil {
		t.Fatalf("Init failed on a dangling symlink: %v", err)
	}
}

func TestDecodeJSONRefusesContentAfterTheDocument(t *testing.T) {
	var doc map[string]any
	if err := decodeJSON([]byte("{\"a\": 1}\n// mine\n"), &doc); err == nil {
		t.Error("a trailing comment was accepted and would be dropped by the rewrite")
	}
	for _, ok := range []string{"", "  \n", "{\"a\": 1}\n", "{}"} {
		d := map[string]any{}
		if err := decodeJSON([]byte(ok), &d); err != nil || len(d) > 1 {
			t.Errorf("%q: %v %v", ok, d, err)
		}
	}
}

func TestCopyTreeKeepsASecretFilePrivate(t *testing.T) {
	src := filepath.Join(t.TempDir(), "skill")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{".env": 0o600, "run.sh": 0o755, "SKILL.md": 0o644} {
		if err := os.WriteFile(filepath.Join(src, name), []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := copyTree(src, dst, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{".env": 0o600, "run.sh": 0o755, "SKILL.md": 0o644} {
		if st, err := os.Stat(filepath.Join(dst, name)); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", name, st, err, want)
		}
	}
}

func TestBackupOfASymlinkedDirectoryCopiesItsContent(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "SKILL.md"), []byte("body"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	dest, err := backup(filepath.Join(root, "backups"), link)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "SKILL.md")); err != nil || string(got) != "body" {
		t.Errorf("backup %s holds %q, %v", dest, got, err)
	}
}

// Two removals of one name in the same second must keep separate backups.
func TestTwoRemovalsInOneSecondKeepTwoBackups(t *testing.T) {
	l := testLayout(t)
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	var skills, commands []string
	for _, body := range []string{"first", "second"} {
		if err := os.MkdirAll(l.SkillDir("demo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.SkillDir("demo"), "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.SkillDir("demo"), body+".txt"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		dest, err := l.RemoveSkill("demo")
		if err != nil {
			t.Fatal(err)
		}
		skills = append(skills, dest)
		if err := os.WriteFile(l.CommandPath("deploy"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if dest, err = l.RemoveCommand("deploy"); err != nil {
			t.Fatal(err)
		}
		commands = append(commands, dest)
	}
	if skills[0] == skills[1] || commands[0] == commands[1] {
		t.Fatalf("one backup for two removals: skills %v, commands %v", skills, commands)
	}
	for i, body := range []string{"first", "second"} {
		if got, _ := os.ReadFile(filepath.Join(skills[i], "SKILL.md")); string(got) != body {
			t.Errorf("skill backup %s holds %q, want %q", skills[i], got, body)
		}
		if entries, _ := os.ReadDir(skills[i]); len(entries) != 2 {
			t.Errorf("skill backup %s holds %d files, want 2", skills[i], len(entries))
		}
		if got, _ := os.ReadFile(commands[i]); string(got) != body {
			t.Errorf("command backup %s holds %q, want %q", commands[i], got, body)
		}
	}
}

func TestBackupKeepsSameBasenameFromTwoDirs(t *testing.T) {
	l := testLayout(t)
	a := filepath.Join(t.TempDir(), "settings.json")
	b := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(a, []byte("AAAA"), 0o644)
	_ = os.WriteFile(b, []byte("BBBB"), 0o644)
	pa, err := backup(l.BackupsDir(), a)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := backup(l.BackupsDir(), b)
	if err != nil {
		t.Fatal(err)
	}
	if pa == pb {
		t.Fatalf("both backups went to %s", pa)
	}
	if got, _ := os.ReadFile(pa); string(got) != "AAAA" {
		t.Errorf("first backup = %q, want AAAA", got)
	}
}

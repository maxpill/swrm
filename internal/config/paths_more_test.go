package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeIgnoresRelativeXDG(t *testing.T) {
	t.Setenv("SWRM_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative/dir")
	if got := Home(); !filepath.IsAbs(got) || strings.Contains(got, "relative") {
		t.Errorf("Home() = %q, want absolute path ignoring relative XDG", got)
	}
	abs := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", abs)
	if got := Home(); got != filepath.Join(abs, "swrm") {
		t.Errorf("Home() = %q", got)
	}
}

func TestHomeWithoutUserHomeIsAbsolute(t *testing.T) {
	t.Setenv("SWRM_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if got := Home(); !filepath.IsAbs(got) {
		t.Errorf("Home() = %q, want absolute", got)
	}
}

func TestIsTempPath(t *testing.T) {
	tmp := t.TempDir()
	cases := map[string]bool{
		"/tmp/x/swrm":                     true,
		"/private/tmp/swrm":               true,
		filepath.Join(tmp, "swrm"):        true,
		"/x/go-build123/b001/exe/swrm":    true,
		"/home/u/projects/tmp/tools/swrm": false,
		"/opt/homebrew/bin/swrm":          false,
		"/usr/local/mytmp/swrm":           false,
	}
	for p, want := range cases {
		if got := IsTempPath(p); got != want {
			t.Errorf("IsTempPath(%q) = %v, want %v", p, got, want)
		}
	}
	if r, err := filepath.EvalSymlinks(tmp); err == nil && !IsTempPath(filepath.Join(r, "swrm")) {
		t.Errorf("resolved temp dir %q not detected", r)
	}
}

func TestSwrmBinaryPrefersRunningExecutable(t *testing.T) {
	t.Setenv("SWRM_BIN", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	local := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "swrm"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executable
	t.Cleanup(func() { executable = old })

	executable = func() (string, error) { return "/opt/homebrew/bin/swrm", nil }
	if got := SwrmBinary(); got != "/opt/homebrew/bin/swrm" {
		t.Errorf("SwrmBinary() = %q, want running executable", got)
	}

	executable = func() (string, error) { return "/tmp/go-build1/b001/exe/swrm", nil }
	if got := SwrmBinary(); got != filepath.Join(local, "swrm") {
		t.Errorf("SwrmBinary() = %q, want ~/.local/bin fallback for temp exe", got)
	}
}

func TestWriteFileAtomicKeepsSymlinkAndTighterMode(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "variants.toml")
	_ = os.MkdirAll(filepath.Dir(real), 0o755)
	_ = os.WriteFile(real, []byte("a"), 0o600)
	link := filepath.Join(dir, "variants.toml")
	if err := os.Symlink("dotfiles/variants.toml", link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(link, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was replaced by a regular file")
	}
	if st, _ := os.Stat(real); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want the existing 0600 kept", st.Mode().Perm())
	}
	if data, _ := os.ReadFile(real); string(data) != "b" {
		t.Errorf("content not written through the link: %q", data)
	}
}

func TestWriteFileAtomicRefusesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(filepath.Join(dir, "missing", "CLAUDE.md"), link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(link, []byte("x"), 0o644); err == nil {
		t.Error("wrote over a symlink whose target is missing")
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("dangling symlink was replaced by a regular file")
	}
}

// Linux's os.Executable resolves /proc/self/exe to the install's real path, which a package upgrade can delete.
// The PATH name of the same file is kept instead.
func TestSwrmBinaryPrefersThePathNameOfTheRunningFile(t *testing.T) {
	t.Setenv("SWRM_BIN", "")
	t.Setenv("HOME", t.TempDir())
	// Outside every temp root: a pinned path under one is never kept.
	root, err := os.MkdirTemp(".", ".swrmbin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if root, err = filepath.Abs(root); err != nil {
		t.Fatal(err)
	}
	if IsTempPath(root) {
		t.Skip("the checkout itself is under a temp directory")
	}
	cellar := filepath.Join(root, "Cellar", "swrm", "0.2.4", "bin", "swrm")
	bin := filepath.Join(root, "bin")
	other := filepath.Join(root, "other")
	for _, d := range []string{filepath.Dir(cellar), bin, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(cellar, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cellar, filepath.Join(bin, "swrm")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "swrm"), []byte("y"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executable
	t.Cleanup(func() { executable = old })
	executable = func() (string, error) { return cellar, nil }

	t.Setenv("PATH", bin)
	if got := SwrmBinary(); got != filepath.Join(bin, "swrm") {
		t.Errorf("SwrmBinary() = %q, want the PATH link to the running file", got)
	}
	t.Setenv("PATH", other)
	if got := SwrmBinary(); got != cellar {
		t.Errorf("SwrmBinary() = %q, want the running file when PATH holds another swrm", got)
	}
}

func TestInstalledSwrmIgnoresAnotherRunningBuild(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(home, "tmp")) // the fixture's own dirs must not count as temp
	oldExe := executable
	t.Cleanup(func() { executable = oldExe })
	executable = func() (string, error) { return "/work/tree/swrm", nil }
	bin := filepath.Join(home, "installed")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "swrm"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("SWRM_BIN", "")
	if got := InstalledSwrm(); got != filepath.Join(bin, "swrm") {
		t.Errorf("InstalledSwrm() = %q, want the swrm on PATH", got)
	}
	t.Setenv("PATH", filepath.Join(home, "empty"))
	if got := InstalledSwrm(); got != "/work/tree/swrm" {
		t.Errorf("InstalledSwrm() = %q, want the running build when PATH has none", got)
	}
}

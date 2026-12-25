// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// aliasEnv points $HOME and $SHELL at a temp dir with an empty PATH, so a
// binary on the developer's machine can never decide the test.
func aliasEnv(t *testing.T, shell string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/"+shell)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("ZDOTDIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	return home
}

func TestInstallAliasWritesManagedBlock(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(rc, []byte("export EDITOR=vim\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, changed, err := InstallAlias(DefaultAliasName, false)
	if err != nil || !changed {
		t.Fatalf("install: changed=%v err=%v", changed, err)
	}
	data, err := os.ReadFile(rc)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, "export EDITOR=vim") {
		t.Error("the user's own rc content was lost")
	}
	if !strings.Contains(got, st.Line) || !strings.HasPrefix(st.Line, "alias s=") {
		t.Errorf("alias line %q not in rc:\n%s", st.Line, got)
	}

	// Idempotent: a second pass must not append a second block.
	if _, changed, err := InstallAlias(DefaultAliasName, false); err != nil || changed {
		t.Fatalf("second install: changed=%v err=%v", changed, err)
	}
	again, _ := os.ReadFile(rc)
	if n := strings.Count(string(again), shellMarkers.Start); n != 1 {
		t.Errorf("want 1 managed block, got %d", n)
	}

	status, err := AliasStatus(DefaultAliasName)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Installed || status.Stale {
		t.Errorf("status after install: %+v", status)
	}
}

func TestRemoveAliasLeavesRestOfRC(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(rc, []byte("before=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InstallAlias(DefaultAliasName, false); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := RemoveAlias(DefaultAliasName); err != nil || !changed {
		t.Fatalf("remove: changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(rc)
	if got := string(data); got != "before=1\n" {
		t.Errorf("rc after remove = %q", got)
	}
	if _, changed, err := RemoveAlias(DefaultAliasName); err != nil || changed {
		t.Fatalf("second remove: changed=%v err=%v", changed, err)
	}
}

func TestAliasStatusReportsStaleBlock(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	block := shellMarkers.Start + "\nalias s=\"/gone/swrm\"\n" + shellMarkers.End + "\n"
	if err := os.WriteFile(rc, []byte(block), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := AliasStatus(DefaultAliasName)
	if err != nil {
		t.Fatal(err)
	}
	if st.Installed || !st.Stale {
		t.Fatalf("want stale, got %+v", st)
	}
	if _, changed, err := InstallAlias(DefaultAliasName, false); err != nil || !changed {
		t.Fatalf("install over stale: changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(rc)
	if strings.Contains(string(data), "/gone/swrm") {
		t.Error("stale alias survived the rewrite")
	}
}

func TestAliasRefusesToShadowExistingDefinition(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(rc, []byte("alias s='git status'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := AliasStatus(DefaultAliasName)
	if err != nil {
		t.Fatal(err)
	}
	if st.Conflict == "" {
		t.Fatal("want a conflict for a hand-written alias")
	}
	if _, changed, err := InstallAlias(DefaultAliasName, false); err == nil || changed {
		t.Fatalf("install should refuse: changed=%v err=%v", changed, err)
	}
	if _, changed, err := InstallAlias(DefaultAliasName, true); err != nil || !changed {
		t.Fatalf("--force should write: changed=%v err=%v", changed, err)
	}
}

// A hand-written alias that already points at swrm means the same thing, so
// taking ownership of it must not be blocked as a conflict.
func TestAliasOwnsHandWrittenSwrmAlias(t *testing.T) {
	home := aliasEnv(t, "zsh")
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("alias s='swrm'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := AliasStatus(DefaultAliasName)
	if err != nil {
		t.Fatal(err)
	}
	if st.Conflict != "" {
		t.Errorf("unexpected conflict: %s", st.Conflict)
	}
}

func TestAliasConflictsWithCommandOnPath(t *testing.T) {
	aliasEnv(t, "zsh")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "s"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	st, err := AliasStatus(DefaultAliasName)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Conflict, "PATH") {
		t.Errorf("conflict = %q, want a PATH collision", st.Conflict)
	}
}

func TestDetectShellPerShell(t *testing.T) {
	for _, tc := range []struct{ shell, want string }{
		{"zsh", ".zshrc"},
		{"bash", ".bashrc"},
		{"fish", filepath.Join(".config", "fish", "config.fish")},
	} {
		home := aliasEnv(t, tc.shell)
		sh, err := DetectShell()
		if err != nil {
			t.Fatalf("%s: %v", tc.shell, err)
		}
		if want := filepath.Join(home, tc.want); sh.RC != want {
			t.Errorf("%s rc = %s, want %s", tc.shell, sh.RC, want)
		}
	}
	aliasEnv(t, "tcsh")
	if _, err := DetectShell(); err == nil {
		t.Error("want an error for an unsupported shell")
	}
}

// zsh reads $ZDOTDIR/.zshrc and fish $XDG_CONFIG_HOME/fish; an alias written
// to ~/.zshrc beside them is never loaded.
func TestDetectShellFollowsZDOTDIRAndXDG(t *testing.T) {
	aliasEnv(t, "zsh")
	zdot := t.TempDir()
	t.Setenv("ZDOTDIR", zdot)
	if sh, err := DetectShell(); err != nil || sh.RC != filepath.Join(zdot, ".zshrc") {
		t.Errorf("zsh rc = %q, %v; want it under ZDOTDIR", sh.RC, err)
	}
	aliasEnv(t, "fish")
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if sh, err := DetectShell(); err != nil || sh.RC != filepath.Join(xdg, "fish", "config.fish") {
		t.Errorf("fish rc = %q, %v; want it under XDG_CONFIG_HOME", sh.RC, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "relative")
	if sh, _ := DetectShell(); !filepath.IsAbs(sh.RC) {
		t.Errorf("a relative XDG_CONFIG_HOME was used: %q", sh.RC)
	}
}

func TestFishAliasSyntax(t *testing.T) {
	home := aliasEnv(t, "fish")
	st, changed, err := InstallAlias(DefaultAliasName, false)
	if err != nil || !changed {
		t.Fatalf("install: changed=%v err=%v", changed, err)
	}
	if strings.Contains(st.Line, "=") {
		t.Errorf("fish alias must not use `=`: %q", st.Line)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "fish", "config.fish")); err != nil {
		t.Errorf("config.fish not created: %v", err)
	}
}

// Removing must refuse a name other than the one the managed block holds.
func TestRemoveAliasRefusesAnotherName(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	if _, _, err := InstallAlias("sw", false); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(rc)
	if _, changed, err := RemoveAlias("other"); err == nil || changed {
		t.Fatalf("removed alias sw when asked for other: changed=%v err=%v", changed, err)
	}
	if after, _ := os.ReadFile(rc); string(after) != string(before) {
		t.Error("rc changed by a refused remove")
	}
	if _, changed, err := RemoveAlias("sw"); err != nil || !changed {
		t.Fatalf("remove sw: changed=%v err=%v", changed, err)
	}
}

func TestAliasRejectsUnsafeNames(t *testing.T) {
	home := aliasEnv(t, "zsh")
	for _, name := range []string{"a b", "x;rm -rf ~", "$(id)", "a/b", "-x"} {
		if _, _, err := InstallAlias(name, false); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
		t.Error("a rejected name still wrote the rc")
	}
}

func TestSecondAliasEditKeepsTheOriginalBackup(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	orig := "export EDITOR=vim\n"
	if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InstallAlias(DefaultAliasName, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveAlias(DefaultAliasName); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(rc + ".swrm-bak")
	if err != nil || string(got) != orig {
		t.Errorf("backup = %q, %v; want the original rc after a second edit", got, err)
	}
}

func TestInstallAliasBacksUpRCFirst(t *testing.T) {
	home := aliasEnv(t, "zsh")
	rc := filepath.Join(home, ".zshrc")
	orig := "export EDITOR=vim\n"
	if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InstallAlias(DefaultAliasName, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(rc + ".swrm-bak")
	if err != nil || string(got) != orig {
		t.Errorf("backup = %q, %v; want the pre-edit rc", got, err)
	}
}

func TestAliasLineQuotesWithSingleQuotes(t *testing.T) {
	got := Shell{Name: "zsh"}.aliasLine("s", "/opt/it's $HOME/swrm")
	want := `alias s='/opt/it'\''s $HOME/swrm'`
	if got != want {
		t.Errorf("line = %s, want %s", got, want)
	}
}

func TestInstallAliasWritesThroughSymlinkedRC(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	real := filepath.Join(home, "dotfiles-zshrc")
	if err := os.WriteFile(real, []byte("export A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".zshrc")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InstallAlias("sw", false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(home, ".zshrc")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("rc symlink was replaced: %v", err)
	}
	got, _ := os.ReadFile(real)
	if !strings.Contains(string(got), "alias sw=") {
		t.Errorf("alias not written through the link:\n%s", got)
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600 preserved", fi.Mode().Perm())
	}
}

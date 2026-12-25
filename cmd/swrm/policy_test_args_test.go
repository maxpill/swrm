// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParsePolicyTestArgs(t *testing.T) {
	for _, c := range []struct {
		name    string
		args    []string
		want    policyTestOptions
		wantErr bool
	}{
		{name: "plain command", args: []string{"git", "push"}, want: policyTestOptions{CLI: "claude", Command: "git push"}},
		{name: "double dash ends our flags", args: []string{"--", "gh repo delete x"}, want: policyTestOptions{CLI: "claude", Command: "gh repo delete x"}},
		{name: "flags then double dash", args: []string{"-v", "--cli", "codex", "--", "-v", "x"}, want: policyTestOptions{CLI: "codex", Verbose: true, Command: "-v x"}},
		{name: "cli equals", args: []string{"--cli=opencode", "ls"}, want: policyTestOptions{CLI: "opencode", Command: "ls"}},
		{name: "cli equals before double dash", args: []string{"--cli=codex", "--", "ls", "--cli=x"}, want: policyTestOptions{CLI: "codex", Command: "ls --cli=x"}},
		{name: "verbose long", args: []string{"--verbose", "ls"}, want: policyTestOptions{CLI: "claude", Verbose: true, Command: "ls"}},
		{name: "command words keep their own flags", args: []string{"ls", "--", "-v"}, want: policyTestOptions{CLI: "claude", Command: "ls -- -v"}},
		{name: "unknown short flag", args: []string{"-x", "ls"}, wantErr: true},
		{name: "unknown long flag", args: []string{"--bogus", "ls"}, wantErr: true},
		{name: "flag typo before double dash", args: []string{"--cli-", "--", "ls"}, wantErr: true},
		{name: "unknown cli", args: []string{"--cli=bogus", "ls"}, wantErr: true},
		{name: "cli without a name", args: []string{"--cli"}, wantErr: true},
		{name: "no command", args: nil, wantErr: true},
		{name: "nothing after double dash", args: []string{"--"}, wantErr: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := parsePolicyTestArgs(c.args)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, c.wantErr)
			}
			if !c.wantErr && got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// Any failure of `swrm policy test` is exit 2: 1 means "ask", and a check that
// never ran must not read as one.
func TestPolicyTestExitCodes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := filepath.Join(t.TempDir(), "swrm")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	home := t.TempDir()
	hooksDir := filepath.Join(home, "store", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	policy := "[[rule]]\nid = \"no-delete\"\nmatch = [\"gh repo delete *\"]\ndecision = \"deny\"\n\n" +
		"[[rule]]\nid = \"ask-pip\"\nmatch = [\"pip install*\"]\ndecision = \"ask\"\n\n" +
		"[[rule]]\nid = \"apfs\"\nmatch = [\"diskutil apfs delete.*\"]\nmatch_type = \"regex\"\ndecision = \"deny\"\n"
	if err := os.WriteFile(filepath.Join(hooksDir, "policy.toml"), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"--", "gh repo delete x"}, 2},
		{[]string{"gh", "repo", "delete", "x"}, 2},
		{[]string{"--cli=codex", "--", "gh repo \"delete\" x"}, 2},
		{[]string{"pip install x"}, 1},
		{[]string{"--", "ls"}, 0},
		{[]string{"-x", "gh repo delete x"}, 2},
		{[]string{"--cli=bogus", "ls"}, 2},
		{[]string{"--", "diskutil apfs deleteContainer disk4"}, 2},
		{[]string{"--cli=opencode", "--", "diskutil apfs deleteContainer disk4"}, 0},
		{[]string{"--cli=opencode", "--", "gh repo delete x"}, 2},
		{[]string{"--cli=cursor", "--", "gh repo delete x"}, 0},
		{[]string{"--"}, 2},
	} {
		cmd := exec.Command(bin, append([]string{"policy", "test"}, c.args...)...)
		cmd.Env = append(os.Environ(), "SWRM_HOME="+home)
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != c.want {
			t.Errorf("swrm policy test %q: exit %d, want %d", c.args, code, c.want)
		}
	}
}

func TestParsePolicyTestArgsStopsAtFirstCommandWord(t *testing.T) {
	got, err := parsePolicyTestArgs([]string{"--cli", "codex", "git", "push", "-v", "--cli", "x"})
	if err != nil {
		t.Fatal(err)
	}
	if got.CLI != "codex" || got.Verbose || got.Command != "git push -v --cli x" {
		t.Errorf("got %+v", got)
	}
}

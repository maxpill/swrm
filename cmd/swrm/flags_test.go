// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"testing"
)

func TestSplitFlags(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{[]string{"x", "--cmd=npx", "--arg", "--port=3"}, []string{"x", "--cmd", "npx", "--arg", "--port=3"}},
		{[]string{"--arg=--cmd=y"}, []string{"--arg", "--cmd=y"}},
		{[]string{"--arg", "--", "--cmd=a"}, []string{"--arg", "--", "--cmd", "a"}},
		{[]string{"x", "--", "srv", "--cmd=a"}, []string{"x", "--", "srv", "--cmd=a"}},
		{[]string{"--json=1", "--arg"}, []string{"--json=1", "--arg"}},
	} {
		if got := splitFlags(c.in, "--cmd", "--arg"); !slices.Equal(got, c.want) {
			t.Errorf("splitFlags(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEqualsFormIsAcceptedByEveryValueFlag(t *testing.T) {
	if o, err := parseMCPWriteArgs([]string{"s", "--cmd=npx", "--arg=-y", "--env=KEY"}, false); err != nil || o.Command != "npx" || !slices.Equal(o.Args, []string{"-y"}) || !slices.Equal(o.Env, []string{"KEY"}) {
		t.Errorf("mcp add: %+v, %v", o, err)
	}
	if o, err := parseForkArgs([]string{"codex/x", "--at=a1"}); err != nil || o.At != "a1" {
		t.Errorf("fork: %+v, %v", o, err)
	}
	if f, err := parseProfileFlags([]string{"--home=/h", "--env=A=1"}); err != nil || f.home == nil || *f.home != "/h" || !slices.Equal(f.env, []string{"A=1"}) {
		t.Errorf("profile add: %+v, %v", f, err)
	}
	if o, err := parseSkillNewArgs([]string{"s", "--description=a=b"}); err != nil || o.Description != "a=b" {
		t.Errorf("skill new: %+v, %v", o, err)
	}
	if r, _, err := parsePolicyAddArgs([]string{"--id=x", "--deny", "--match=dd if=*"}); err != nil || !slices.Equal(r.Match, []string{"dd if=*"}) {
		t.Errorf("policy add: %+v, %v", r, err)
	}
	if o, err := parseConfigExportArgs([]string{"--out=b.json"}); err != nil || o.Out != "b.json" {
		t.Errorf("config export: %+v, %v", o, err)
	}
}

func TestHelpAfterAPositional(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"export", "codex/x", "--help"}, true},
		{[]string{"mcp", "add", "srv", "-h"}, true},
		{[]string{"mcp", "add", "srv", "--arg", "-h"}, false},
		{[]string{"mcp", "add", "srv", "--", "npx", "-h"}, false},
		{[]string{"policy", "test", "ls", "-h"}, false},
	} {
		if got := asksHelp(c.args); got != c.want {
			t.Errorf("asksHelp(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

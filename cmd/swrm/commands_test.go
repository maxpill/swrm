// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCommandHelpPrintsOnlyThatCommandsUsage(t *testing.T) {
	for _, args := range [][]string{{"sync", "--help"}, {"doctor", "-h"}, {"export", "--help"}, {"config", "export", "-h"}} {
		if !printCommandHelp(args) {
			t.Errorf("%v: help not handled", args)
		}
	}
	if printCommandHelp([]string{"claude", "--help"}) {
		t.Error("a launch passthrough must reach the vendor CLI")
	}
	if printCommandHelp([]string{"sync", "--dry-run"}) {
		t.Error("a normal flag was read as help")
	}
}

func TestUnknownSubListsValidOnes(t *testing.T) {
	err := unknownSub("trash", "nope")
	for _, want := range []string{`"nope"`, "list", "restore", "purge"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
}

func TestCompletionCoversCommandsAndSubcommands(t *testing.T) {
	for _, shell := range completionShells {
		var b strings.Builder
		if err := writeCompletion(&b, shell); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"sessions", "doctor", "completion", "claude", "rotate", "failover", "purge"} {
			if !strings.Contains(b.String(), want) {
				t.Errorf("%s script lacks %q", shell, want)
			}
		}
	}
	if err := runCompletion([]string{"powershell"}); err == nil {
		t.Error("unsupported shell accepted")
	}
}

// zsh loads completion files from fpath by their first line, so the script must start with `#compdef swrm`.
func TestZshCompletionLoadsFromFpath(t *testing.T) {
	var b strings.Builder
	if err := writeCompletion(&b, "zsh"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "#compdef swrm\n") {
		t.Fatalf("zsh script does not start with #compdef:\n%s", b.String())
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "_swrm"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(zsh, "-f", "-c", `fpath=("$1" $fpath); autoload -Uz compinit; compinit -u -D; print -r -- "$_comps[swrm]"; source "$1/_swrm"; print -r -- "$_comps[swrm]"`, "zsh", dir).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "_swrm\n_swrm" {
		t.Errorf("zsh did not register the completion from fpath and from source: %v\n%s", err, out)
	}
}

func TestSessionsAndDoctorRejectUnknownFlags(t *testing.T) {
	if _, err := parseSessionsArgs([]string{"--jsno"}); err == nil {
		t.Error("sessions accepted an unknown flag")
	}
	if j, err := parseSessionsArgs([]string{"--json"}); err != nil || !j {
		t.Errorf("--json = %v, %v", j, err)
	}
	if o, err := parseDoctorArgs([]string{"--json"}); err != nil || !o.JSON {
		t.Errorf("doctor --json = %+v, %v", o, err)
	}
}

func TestForkableCLIsComeFromCapabilities(t *testing.T) {
	got := strings.Join(forkableCLIs(), ",")
	if !strings.Contains(got, "codex") || strings.Contains(got, "claude") {
		t.Errorf("forkableCLIs = %q", got)
	}
}

func TestListingCommandsWorkOnAReadOnlyHome(t *testing.T) {
	ro := t.TempDir()
	home := filepath.Join(ro, "swrm")
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	t.Setenv("SWRM_HOME", home)
	if err := runMCP([]string{"list"}); err != nil {
		t.Errorf("mcp list: %v", err)
	}
	if err := runStore([]string{"skills"}); err != nil {
		t.Errorf("store skills: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("listing created %s", home)
	}
}

func TestHelpFlagInACommandLineIsNotOurs(t *testing.T) {
	for _, args := range [][]string{{"policy", "test", "ls", "-h"}, {"mcp", "add", "x", "--", "npx", "-h"}, {"mcp", "add", "x", "--arg", "-h"}, {"policy", "test", "ls", "--help"}} {
		if printCommandHelp(args) {
			t.Errorf("%v read as help", args)
		}
	}
	for _, args := range [][]string{{"mcp", "add", "-h"}, {"mcp", "add", "x", "-h"}} {
		if !printCommandHelp(args) {
			t.Errorf("%v not read as help", args)
		}
	}
}

func TestWizardArgs(t *testing.T) {
	if s, err := parseWizardArgs([]string{"--step=doctor"}); err != nil || s != "doctor" {
		t.Errorf("--step=doctor = %q, %v", s, err)
	}
	if s, err := parseWizardArgs([]string{"--step", "alias"}); err != nil || s != "alias" {
		t.Errorf("--step alias = %q, %v", s, err)
	}
	for _, bad := range [][]string{{"--stpe=x"}, {"--step"}, {"detect"}} {
		if _, err := parseWizardArgs(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestProfileHelpShowsUsageTargetAsOptional(t *testing.T) {
	var lines string
	for _, sec := range helpSections {
		for _, c := range sec.cmds {
			if slices.Contains(c.names, "profile") {
				lines = c.lines
			}
		}
	}
	if !strings.Contains(lines, "profile usage [<cli>@<name>]") {
		t.Errorf("profile help does not show usage's optional target:\n%s", lines)
	}
}

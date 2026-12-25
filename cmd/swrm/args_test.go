// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

func TestParseTrashArgsDefaultsToList(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"list"}, {"ls"}} {
		got, err := parseTrashArgs(args)
		if err != nil {
			t.Fatalf("parseTrashArgs(%v): %v", args, err)
		}
		if got.Verb != "list" {
			t.Errorf("parseTrashArgs(%v).Verb = %q", args, got.Verb)
		}
	}
}

// Purge deletes permanently, so a bare `swrm trash purge` must not mean
// "everything". 30 days is the safe reading.
func TestParseTrashPurgeDefaultsToThirtyDays(t *testing.T) {
	got, err := parseTrashArgs([]string{"purge"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Days != 30 {
		t.Errorf("bare purge = %d days, want 30 — 0 would delete everything", got.Days)
	}

	all, err := parseTrashArgs([]string{"purge", "0"})
	if err != nil {
		t.Fatal(err)
	}
	if all.Days != 0 {
		t.Errorf("explicit 0 = %d", all.Days)
	}
}

func TestParseTrashPurgeRejectsNonsense(t *testing.T) {
	for _, arg := range []string{"soon", "-5", "3.5", ""} {
		if _, err := parseTrashArgs([]string{"purge", arg}); err == nil {
			t.Errorf("purge %q was accepted", arg)
		}
	}
}

func TestParseTrashRestoreRequiresAFullKey(t *testing.T) {
	got, err := parseTrashArgs([]string{"restore", "claude/abc-123"})
	if err != nil {
		t.Fatal(err)
	}
	if got.CLI != "claude" || got.ID != "abc-123" {
		t.Errorf("got %+v", got)
	}

	for _, arg := range []string{"claude", "/abc", "claude/", ""} {
		_, err := parseTrashArgs([]string{"restore", arg})
		if err == nil {
			t.Errorf("restore %q was accepted", arg)
			continue
		}
		if !strings.Contains(err.Error(), "trash list") {
			t.Errorf("error for %q does not say how to find the key: %v", arg, err)
		}
	}
	if _, err := parseTrashArgs([]string{"restore"}); err == nil {
		t.Error("restore with no argument was accepted")
	}
}

func TestParseTrashUnknownVerb(t *testing.T) {
	_, err := parseTrashArgs([]string{"empty"})
	if err == nil {
		t.Fatal("unknown verb accepted")
	}
	if !strings.Contains(err.Error(), "list, restore or purge") {
		t.Errorf("error does not list the options: %v", err)
	}
}

func TestParseSyncArgs(t *testing.T) {
	if got, _ := parseSyncArgs(nil); got.DryRun {
		t.Error("dry-run defaulted on")
	}
	for _, flag := range []string{"--dry-run", "-n"} {
		got, err := parseSyncArgs([]string{flag})
		if err != nil || !got.DryRun {
			t.Errorf("%s: %+v %v", flag, got, err)
		}
	}
	// A typo must not silently perform a real sync.
	if _, err := parseSyncArgs([]string{"--dryrun"}); err == nil {
		t.Error("--dryrun was accepted, which would run a real sync")
	}

	if got, err := parseSyncArgs([]string{"--adopt"}); err != nil || !got.Adopt {
		t.Errorf("--adopt: %+v %v", got, err)
	}
	if got, err := parseSyncArgs([]string{"--reconcile"}); err != nil || !got.Reconcile {
		t.Errorf("--reconcile: %+v %v", got, err)
	}
	for _, tc := range []struct{ arg, want string }{{"--auto=on", "on"}, {"--auto=off", "off"}} {
		got, err := parseSyncArgs([]string{tc.arg})
		if err != nil || got.Auto != tc.want {
			t.Errorf("%s → %q (%v)", tc.arg, got.Auto, err)
		}
	}
	if _, err := parseSyncArgs([]string{"--auto=maybe"}); err == nil {
		t.Error("--auto=maybe was accepted")
	}
	// --auto only flips a switch. Combining it with a sync flag means the
	// user expected a sync to happen too, and it would not have.
	if _, err := parseSyncArgs([]string{"--auto=on", "--adopt"}); err == nil {
		t.Error("--auto with --adopt was accepted, and would silently skip the adoption")
	}
	if _, err := parseSyncArgs([]string{"--auto=on", "--reconcile"}); err == nil {
		t.Error("--auto with --reconcile was accepted, and would silently skip the adoption")
	}
}

func TestParseStatsArgs(t *testing.T) {
	for _, tc := range []struct{ flag, want string }{
		{"--today", "today"}, {"--week", "week"}, {"--month", "month"},
	} {
		got, err := parseStatsArgs([]string{tc.flag})
		if err != nil || got.Range != tc.want {
			t.Errorf("%s → %q (%v)", tc.flag, got.Range, err)
		}
	}
	if got, _ := parseStatsArgs(nil); got.Range != "" {
		t.Errorf("default range = %q, want all time", got.Range)
	}
	if got, _ := parseStatsArgs([]string{"--refresh-prices"}); !got.RefreshPrices {
		t.Error("--refresh-prices not parsed")
	}
	// Two ranges are a mistake worth surfacing, not silently resolving.
	if _, err := parseStatsArgs([]string{"--week", "--month"}); err == nil {
		t.Error("conflicting ranges accepted")
	}
	if _, err := parseStatsArgs([]string{"--yesterday"}); err == nil {
		t.Error("unknown range accepted")
	}
}

func TestParseSearchArgs(t *testing.T) {
	got, err := parseSearchArgs([]string{"pricing", "table"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Query != "pricing table" {
		t.Errorf("query = %q", got.Query)
	}

	if got, _ := parseSearchArgs([]string{"--reindex"}); !got.Reindex || got.Query != "" {
		t.Errorf("--reindex alone = %+v", got)
	}
	if _, err := parseSearchArgs(nil); err == nil {
		t.Error("empty search accepted")
	}
	if _, err := parseSearchArgs([]string{"--wat"}); err == nil {
		t.Error("unknown flag accepted")
	}
}

func TestParseLaunchArgsExtractsPresetEnvAndVendorArgs(t *testing.T) {
	got, err := parseLaunchArgs([]string{
		"--preset", "qwen",
		"--env", "ANTHROPIC_BASE_URL=https://example.com/anthropic",
		"--env=ANTHROPIC_MODEL=qwen3.8-max",
		"--", "-p", "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Preset != "qwen" {
		t.Fatalf("preset = %q", got.Preset)
	}
	if !slices.Equal(got.Env, []string{
		"ANTHROPIC_BASE_URL=https://example.com/anthropic",
		"ANTHROPIC_MODEL=qwen3.8-max",
	}) {
		t.Fatalf("env = %#v", got.Env)
	}
	if !slices.Equal(got.Args, []string{"-p", "hello"}) {
		t.Fatalf("args = %#v", got.Args)
	}

	if got, err := parseLaunchArgs([]string{"--preset=qwen"}); err != nil || got.Preset != "qwen" {
		t.Fatalf("--preset= form: %+v, %v", got, err)
	}
}

func TestParseLaunchArgsRejectsMalformedInput(t *testing.T) {
	for _, args := range [][]string{
		{"--env"}, {"--env", "ANTHROPIC_MODEL"}, {"--env", "1BAD=value"}, {"--preset"},
	} {
		if _, err := parseLaunchArgs(args); err == nil {
			t.Fatalf("%v was accepted", args)
		}
	}
}

// Every parse error should say what to do, not just what went wrong.
func TestParseErrorsAreActionable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"trash restore", mustErr(parseTrashArgs([]string{"restore"}))},
		{"trash purge", mustErr(parseTrashArgs([]string{"purge", "x"}))},
		{"sync flag", mustErr(parseSyncArgs([]string{"--nope"}))},
		{"stats flag", mustErr(parseStatsArgs([]string{"--nope"}))},
		{"empty search", mustErr(parseSearchArgs(nil))},
	} {
		if tc.err == nil {
			t.Fatalf("%s: expected an error", tc.name)
		}
		msg := tc.err.Error()
		if !strings.Contains(msg, "swrm") && !strings.Contains(msg, "expected") {
			t.Errorf("%s: %q neither shows the command nor says what was expected", tc.name, msg)
		}
	}
}

// mustErr discards the value and keeps the error, so table entries stay
// on one line.
func mustErr[T any](_ T, err error) error { return err }

func TestParseConfigExportArgs(t *testing.T) {
	got, err := parseConfigExportArgs([]string{"-o", "b.json", "--gist", "--public", "-m", "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Out != "b.json" || !got.Gist || !got.Public || got.Message != "hi" {
		t.Fatalf("parsed wrong: %+v", got)
	}
	if got.WithSecrets {
		t.Error("redaction must be the default")
	}
	if !got.Upload() {
		t.Error("--gist is an upload destination")
	}
}

// Publishing a verbatim bundle publishes credentials. It must never happen as
// a side effect of two flags that each look harmless.
func TestParseConfigExportArgsGuardsPublishingSecrets(t *testing.T) {
	for _, args := range [][]string{
		{"--with-secrets", "--gist", "--public"},
		{"--with-secrets", "--repo", "me/dotfiles", "--path", "c.json"},
	} {
		if _, err := parseConfigExportArgs(args); err == nil {
			t.Fatalf("%v was accepted without --force-public-secrets", args)
		}
		forced := append(append([]string{}, args...), "--force-public-secrets")
		if _, err := parseConfigExportArgs(forced); err != nil {
			t.Fatalf("%v: %v", forced, err)
		}
	}
}

func TestParseConfigExportArgsRejectsIncompleteFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"repo without path", []string{"--repo", "me/dotfiles"}},
		{"repo not owner/name", []string{"--repo", "dotfiles", "--path", "c.json"}},
		{"path without repo", []string{"--path", "c.json"}},
		{"public without gist", []string{"--public"}},
		{"missing value", []string{"-o"}},
		{"unknown flag", []string{"--nope"}},
		{"stdout with gist", []string{"-o", "-", "--gist"}},
		{"stdout with repo", []string{"-o", "-", "--repo", "me/d", "--path", "c.json"}},
	} {
		if _, err := parseConfigExportArgs(tc.args); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
}

func TestParseConfigImportArgs(t *testing.T) {
	got, err := parseConfigImportArgs([]string{"b.json", "--force", "--prune-skills", "-n", "--memory"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "b.json" || !got.Force || !got.PruneSkills || !got.DryRun || !got.Memory {
		t.Fatalf("parsed wrong: %+v", got)
	}
	if stdin, err := parseConfigImportArgs([]string{"-"}); err != nil || stdin.Source != "-" {
		t.Fatalf("- should mean stdin: %+v %v", stdin, err)
	}
	for _, args := range [][]string{nil, {"--force"}, {"a", "b"}, {"--nope", "a"}} {
		if _, err := parseConfigImportArgs(args); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}

// `swrm -` resumes the session in the current project, not the globally newest.
func TestMostRecentInPrefersTheCurrentProject(t *testing.T) {
	now := time.Now()
	sessions := []adapter.Session{
		{CLI: "claude", ID: "elsewhere-newer", Cwd: "/w/other", LastActiveAt: now},
		{CLI: "codex", ID: "here-older", Cwd: "/w/swrm", LastActiveAt: now.Add(-time.Hour)},
	}
	got := mostRecentIn(sessions, "/w/swrm")
	if got == nil || got.ID != "here-older" {
		t.Fatalf("got %+v, want the older session in this project", got)
	}
	// The global pick is still the newer one, which is what --any asks for.
	if g := mostRecent(sessions); g.ID != "elsewhere-newer" {
		t.Errorf("mostRecent = %s, want elsewhere-newer", g.ID)
	}
}

// Running from a subdirectory must still find the project's sessions, and a
// session recorded deeper than the cwd counts too.
func TestMostRecentInMatchesUpAndDown(t *testing.T) {
	now := time.Now()
	sessions := []adapter.Session{
		{CLI: "claude", ID: "at-root", Cwd: "/w/swrm", LastActiveAt: now.Add(-2 * time.Hour)},
		{CLI: "claude", ID: "in-subdir", Cwd: "/w/swrm/internal/tui", LastActiveAt: now.Add(-time.Hour)},
	}
	if got := mostRecentIn(sessions, "/w/swrm/internal"); got == nil {
		t.Error("a session at the project root was not found from a subdirectory")
	}
	if got := mostRecentIn(sessions, "/w/swrm"); got == nil || got.ID != "in-subdir" {
		t.Errorf("got %+v, want the newer subdirectory session", got)
	}
}

// A session started in ~ is an ancestor of every project. It may stand in when
// nothing closer exists, but must not outrank a project's own session.
func TestMostRecentInPrefersTheNearestAncestor(t *testing.T) {
	now := time.Now()
	sessions := []adapter.Session{
		{CLI: "claude", ID: "home", Cwd: "/w", LastActiveAt: now},
		{CLI: "claude", ID: "project", Cwd: "/w/swrm", LastActiveAt: now.Add(-time.Hour)},
	}
	if got := mostRecentIn(sessions, "/w/swrm/internal"); got == nil || got.ID != "project" {
		t.Errorf("got %+v, want the project session over the newer one in ~", got)
	}
	if got := mostRecentIn(sessions[:1], "/w/swrm"); got == nil || got.ID != "home" {
		t.Errorf("got %+v, want the ancestor session when nothing closer exists", got)
	}
}

// A sibling directory sharing a name prefix is a different project. Comparing
// strings rather than path elements would treat swrm-harden as inside swrm.
func TestMostRecentInDoesNotMatchASiblingByPrefix(t *testing.T) {
	sessions := []adapter.Session{
		{CLI: "claude", ID: "harden", Cwd: "/w/swrm-harden", LastActiveAt: time.Now()},
	}
	if got := mostRecentIn(sessions, "/w/swrm"); got != nil {
		t.Errorf("/w/swrm-harden matched /w/swrm: %+v", got)
	}
}

func TestResumeLastRejectsUnknownFlags(t *testing.T) {
	if err := resumeLast([]string{"--bogus"}); err == nil {
		t.Error("an unknown flag was accepted")
	}
}

func TestParseLaunchArgs(t *testing.T) {
	got, err := parseLaunchArgs([]string{"--variant", "minimax", "--env", "FOO=BAR", "hello", "world"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Variant != "minimax" {
		t.Errorf("Variant = %q, want minimax", got.Variant)
	}
	if len(got.Env) != 1 || got.Env[0] != "FOO=BAR" {
		t.Errorf("Env = %v", got.Env)
	}
	if len(got.Args) != 2 || got.Args[0] != "hello" || got.Args[1] != "world" {
		t.Errorf("Args = %v", got.Args)
	}
}

func TestParseVariantFlags(t *testing.T) {
	f, err := parseProfileFlags([]string{"--desc", "d", "--env", "A=1, B=$X"})
	if err != nil || deref(f.desc) != "d" || f.home != nil || !f.envSet || len(f.env) != 2 {
		t.Fatalf("parseProfileFlags = %+v, %v", f, err)
	}
	for _, bad := range [][]string{{"--token", "x"}, {"--desc"}, {"--env", "NOEQ"}} {
		if _, err := parseProfileFlags(bad); err == nil {
			t.Errorf("parseProfileFlags(%q) accepted", bad)
		}
	}
}

func TestParseSearchArgsLimitEqualsAndDoubleDash(t *testing.T) {
	got, err := parseSearchArgs([]string{"--limit=3", "pricing", "--", "-v", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Limit != 3 || got.JSON || got.Query != "pricing -v --json" {
		t.Errorf("got %+v", got)
	}
	if _, err := parseSearchArgs([]string{"--limit=x", "a"}); err == nil {
		t.Error("--limit=x accepted")
	}
}

func TestParsePolicyTestArgsRejectsUnknownCLI(t *testing.T) {
	if _, err := parsePolicyTestArgs([]string{"--cli", "bogus", "ls"}); err == nil {
		t.Error("an unknown --cli was accepted; it would evaluate as a silent allow")
	}
}

func TestMostRecentInIsCaseInsensitiveOnMacOS(t *testing.T) {
	saved := config.CaseInsensitiveFS
	t.Cleanup(func() { config.CaseInsensitiveFS = saved })
	sessions := []adapter.Session{
		{ID: "lower", Cwd: "/Users/test/projects/x", LastActiveAt: time.Unix(200, 0)},
		{ID: "sibling", Cwd: "/Users/test/projects/x-other", LastActiveAt: time.Unix(300, 0)},
	}
	config.CaseInsensitiveFS = true
	if got := mostRecentIn(sessions, "/Users/test/Projects/x"); got == nil || got.ID != "lower" {
		t.Errorf("got %+v, want the lowercase-path session", got)
	}
	if got := mostRecentIn(sessions[1:], "/Users/test/Projects/x"); got != nil && got.ID == "sibling" {
		t.Errorf("x-other matched x: %+v", got)
	}
	config.CaseInsensitiveFS = false
	if got := mostRecentIn(sessions, "/Users/test/Projects/x"); got != nil && got.ID == "lower" {
		t.Errorf("case-sensitive match on a case-sensitive filesystem: %+v", got)
	}
}

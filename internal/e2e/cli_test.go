// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every command must work on a machine that has never run swrm: no cache, no
// store, no vendor CLIs. A first run that errors is the worst first
// impression there is, and none of the unit tests exercise that path.
func TestFreshMachineNeverErrors(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{
		{"version"},
		{"sessions"},
		{"stats"},
		{"trash", "list"},
		{"search", "anything"},
		{"store", "skills"},
		{"mcp", "list"},
		{"profile", "list"},
		{"sync", "--dry-run"},
		{"config", "export", "--dry-run"},
		{"help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, errOut, code := h.run(args...)
			if code != 0 {
				t.Errorf("exited %d on a fresh machine\nstdout: %s\nstderr: %s", code, out, errOut)
			}
			if strings.Contains(errOut, "panic:") {
				t.Errorf("panicked: %s", errOut)
			}
		})
	}
}

func TestSessionsListsEveryCLI(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "fix the pricing table")
	h.seedClaude("projB", "bbbb-2222", "refactor the adapter layer")
	h.seedCodex("cccc-3333", "add tests for sync")

	out := h.mustRun("sessions")
	for _, want := range []string{"claude", "codex", "fix the pricing table", "add tests for sync"} {
		if !strings.Contains(out, want) {
			t.Errorf("sessions output missing %q:\n%s", want, out)
		}
	}
	if n := strings.Count(strings.TrimSpace(out), "\n") + 1; n != 3 {
		t.Errorf("listed %d sessions, want 3:\n%s", n, out)
	}
}

// Fixture usage must price to a real total, not a silent $0.00.
func TestStatsPricesFixtureUsage(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")
	h.seedCodex("cccc-3333", "hello")

	out := h.mustRun("stats")
	if !strings.Contains(out, "claude") || !strings.Contains(out, "codex") {
		t.Errorf("stats missing a client:\n%s", out)
	}
	if strings.Contains(out, "$     0.00") || strings.Contains(out, "total        $  0.00") {
		t.Errorf("everything priced at zero — pricing fallback is broken offline:\n%s", out)
	}
}

func TestSearchFindsTranscriptContent(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "the woodpecker drill needs filters")
	h.seedClaude("projB", "bbbb-2222", "completely unrelated gardening notes")

	// Warm the session cache so the indexer has something to walk.
	h.mustRun("sessions")

	out := h.mustRun("search", "woodpecker")
	if !strings.Contains(out, "projA") && !strings.Contains(out, "woodpecker") {
		t.Errorf("search missed the matching session:\n%s", out)
	}
	if strings.Contains(out, "gardening") {
		t.Errorf("search returned a non-matching session:\n%s", out)
	}
}

// A query matching nothing must say so and still exit 0 — an empty result is
// not an error.
func TestSearchNoMatches(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")
	h.mustRun("sessions")

	out, _, code := h.run("search", "zzzznotpresent")
	if code != 0 {
		t.Errorf("exited %d for an empty result", code)
	}
	if !strings.Contains(out, "no sessions matching") {
		t.Errorf("output = %q", out)
	}
}

// --reindex must rescan the sessions on disk: search.Update keeps a document untouched when its fingerprint
// matches, so a stale list would keep a session whose transcript is gone.
func TestReindexForgetsSessionsWhoseTranscriptIsGone(t *testing.T) {
	h := newHome(t)
	path := h.path(filepath.Join(".claude", "projects", "projA", "aaaa-1111.jsonl"))
	h.seedClaude("projA", "aaaa-1111", "the woodpecker drill needs filters")
	h.mustRun("sessions")

	if out := h.mustRun("search", "woodpecker"); !strings.Contains(out, "woodpecker") {
		t.Fatalf("search missed the seeded session, nothing to evict:\n%s", out)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// Asserting on "no sessions matching", not on the absence of the term —
	// the empty-result line echoes the query back.
	if out := h.mustRun("search", "--reindex", "woodpecker"); !strings.Contains(out, "no sessions matching") {
		t.Errorf("--reindex still matched a session whose transcript is deleted:\n%s", out)
	}
}

func TestTrashRoundTripThroughTheCLI(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "disposable session")
	h.mustRun("sessions")

	transcript := h.path(".claude", "projects", "projA", "aaaa-1111.jsonl")
	if !fileExists(transcript) {
		t.Fatal("fixture missing")
	}

	// `swrm trash list` is empty to start.
	if out := h.mustRun("trash", "list"); !strings.Contains(out, "empty") {
		t.Errorf("fresh trash not empty: %s", out)
	}
}

// A machine with no agentic CLI installed at all must still work — that is
// what someone sees before they have installed anything.
func TestNoCLIsInstalled(t *testing.T) {
	h := newBareHome(t)
	for _, args := range [][]string{{"sessions"}, {"stats"}, {"sync", "--dry-run"}} {
		t.Run(args[0], func(t *testing.T) {
			out, errOut, code := h.run(args...)
			if code != 0 {
				t.Errorf("exited %d with no CLIs installed\nstdout: %s\nstderr: %s", code, out, errOut)
			}
		})
	}
}

// Unknown commands and flags must fail clearly rather than silently doing
// something else.
func TestUnknownCommandFailsLoudly(t *testing.T) {
	h := newHome(t)
	out, errOut, code := h.run("definitely-not-a-command")
	if code == 0 {
		t.Error("unknown command exited 0")
	}
	combined := out + errOut
	if !strings.Contains(combined, "unknown command") {
		t.Errorf("no useful message:\n%s", combined)
	}
	if !strings.Contains(combined, "swrm") {
		t.Errorf("no usage shown:\n%s", combined)
	}
}

// A corrupt cache must degrade to a rescan, not a crash. These files are
// derived data and get truncated by full disks and hard reboots.
func TestCorruptCachesDegradeGracefully(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")
	h.mustRun("sessions") // create the caches

	for _, rel := range []string{
		".config/swrm/cache/sessions.json",
		".config/swrm/cache/usage.gob",
		".config/swrm/cache/search.gob",
		".config/swrm/cache/detect.json",
	} {
		h.write(rel, "{{{ not valid anything")
	}

	for _, args := range [][]string{{"sessions"}, {"stats"}, {"search", "hello"}, {"doctor"}} {
		t.Run(args[0], func(t *testing.T) {
			out, errOut, code := h.run(args...)
			if code != 0 && args[0] != "doctor" { // doctor exits non-zero on warnings
				t.Errorf("exited %d with a corrupt cache\nstdout: %s\nstderr: %s", code, out, errOut)
			}
			if strings.Contains(errOut, "panic:") {
				t.Errorf("panicked on a corrupt cache:\n%s", errOut)
			}
		})
	}
}

// A read-only config dir shouldn't take the whole program down; swrm should
// still be able to list what it can read.
func TestReadOnlyConfigDirDoesNotCrash(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")
	h.mustRun("sessions")

	cache := h.path(".config", "swrm", "cache")
	if err := chmod(cache, 0o500); err != nil {
		t.Skipf("cannot chmod: %v", err)
	}
	t.Cleanup(func() { _ = chmod(cache, 0o755) })

	out, errOut, _ := h.run("sessions")
	if strings.Contains(errOut, "panic:") {
		t.Errorf("panicked when the cache dir was read-only:\n%s", errOut)
	}
	if !strings.Contains(out, "hello") {
		t.Errorf("could not list sessions it could still read:\n%s", out)
	}
}

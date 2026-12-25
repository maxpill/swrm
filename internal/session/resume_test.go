// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package session

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

type dirAdapter struct{ stubAdapter }

func (dirAdapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	return process.Spec{Cmd: "cli", Args: []string{"-r", s.ID}, Dir: s.Cwd}, nil
}

func TestResumeRefusesAMissingDirectory(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "deleted-project")
	_, _, err := Resume(dirAdapter{}, adapter.Session{CLI: "claude", ID: "x", Cwd: gone})
	if err == nil || !strings.Contains(err.Error(), gone) {
		t.Fatalf("err = %v, want it to name %s", err, gone)
	}
}

func TestResumeUsesTheDefaultHomeWithoutAnAccount(t *testing.T) {
	spec, env, err := Resume(dirAdapter{}, adapter.Session{CLI: "claude", ID: "x", Cwd: t.TempDir()})
	if err != nil || env == nil || spec.Args[1] != "x" {
		t.Fatalf("spec=%+v env=%v err=%v, want the plain resume with inherited env", spec, env, err)
	}
}

// A ~/.claude session listed from inside a profile shell must not resume
// under the inherited profile home.
func TestResumeOfADefaultHomeSessionDropsAnInheritedProfileHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SWRM_HOME", filepath.Join(home, "swrm"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "swrm", "accounts", "claude", "work"))
	src := filepath.Join(home, ".claude", "projects", "p", "x.jsonl")
	_, env, err := Resume(dirAdapter{}, adapter.Session{CLI: "claude", ID: "x", Cwd: t.TempDir(), SourcePath: src})
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Errorf("resume env kept %s", kv)
		}
	}
}

func TestResumeReportsAnUnknownAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	_, _, err := Resume(dirAdapter{}, adapter.Session{CLI: "claude", ID: "x", Cwd: t.TempDir(), Account: "work"})
	if err == nil || !strings.Contains(err.Error(), "claude@work") {
		t.Fatalf("err = %v, want it to name the missing profile", err)
	}
}

// Merge replaces a CLI's whole cached set, so only a complete or explicitly
// partial result may reach it.
func TestMergeScanSkipsFailedScans(t *testing.T) {
	cache := empty()
	cache.Merge("claude", []adapter.Session{{CLI: "claude", ID: "kept"}})
	results := make(chan ScanResult, 2)
	results <- ScanResult{CLIID: "claude", Err: errors.New("context deadline exceeded")}
	results <- ScanResult{CLIID: "codex", Sessions: []adapter.Session{{CLI: "codex", ID: "c"}},
		Err: adapter.Partial([]error{errors.New("profile home unreadable")})}
	close(results)

	errs := MergeScan(cache, results)
	if len(errs) != 2 {
		t.Errorf("got %d errors, want both reported", len(errs))
	}
	if cache.ByKey("claude/kept") == nil {
		t.Error("a failed scan erased the cached sessions")
	}
	if cache.ByKey("codex/c") == nil {
		t.Error("a partial scan was not merged")
	}
}

func TestResumeRunsAPresetsSessionOnThePreset(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	vs := &variant.Store{Variants: []variant.Variant{{CLI: "claude", Name: "glm",
		Env: []string{"ANTHROPIC_BASE_URL=https://glm", "ANTHROPIC_MODEL=glm-5", "ANTHROPIC_AUTH_TOKEN=$SWRM_TEST_GLM"}}}}
	if err := vs.Save(); err != nil {
		t.Fatal(err)
	}
	s := adapter.Session{CLI: "claude", ID: "x", Cwd: t.TempDir(), Model: "glm-5"}
	if _, _, err := Resume(dirAdapter{}, s); err == nil || !strings.Contains(err.Error(), "$SWRM_TEST_GLM") {
		t.Errorf("err = %v, want the unset variable named", err)
	}
	t.Setenv("SWRM_TEST_GLM", "k")
	if _, env, err := Resume(dirAdapter{}, s); err != nil || !slices.Contains(env, "ANTHROPIC_BASE_URL=https://glm") {
		t.Errorf("resume left the preset's provider (err %v)", err)
	}
}

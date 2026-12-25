// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hookruntime

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

func evalWith(t *testing.T, policy, payload string) Result {
	t.Helper()
	t.Setenv("SWRM_HOME", filepath.Join(t.TempDir(), "swrm"))
	if policy != "" {
		p := store.Default().HookPolicyPath()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(policy), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := adapter.NewRegistry(claude.New())
	if err != nil {
		t.Fatal(err)
	}
	return Eval(context.Background(), reg, "claude", "", strings.NewReader(payload))
}

const bashPayload = `{"tool_input":{"command":"ls"}}`

func TestEvalFailsClosedOnBrokenPolicy(t *testing.T) {
	r := evalWith(t, "this is [not toml", bashPayload)
	if r.Failure == nil || r.Verdict.Decision != hooks.Deny {
		t.Fatalf("broken policy must deny and report: %+v", r)
	}
	if r.Verdict.Message == "" {
		t.Error("deny needs a message the user can read")
	}
}

func TestEvalFailsClosedOnUnparsablePayload(t *testing.T) {
	r := evalWith(t, "", "not json")
	if r.Failure == nil || r.Verdict.Decision != hooks.Deny {
		t.Fatalf("unparsable payload must deny and report: %+v", r)
	}
}

func TestEvalAllowsNonCommandCall(t *testing.T) {
	r := evalWith(t, "", `{"tool_input":{"file_path":"x"}}`)
	if r.Failure != nil || r.Verdict.Decision != hooks.Allow {
		t.Fatalf("a non-command tool call is allowed: %+v", r)
	}
}

// A profile launch sets its own $HOME, so the default store path can resolve
// to a directory with no policy. The hook only exists while rules do, so that
// is a misresolution and must deny, not allow everything.
func TestEvalDeniesWhenPolicyIsMissing(t *testing.T) {
	r := evalWith(t, "", bashPayload)
	if r.Failure == nil || r.Verdict.Decision != hooks.Deny {
		t.Fatalf("missing policy must deny: %+v", r)
	}
}

func TestEvalUsesPinnedPolicyPath(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	p := filepath.Join(t.TempDir(), "policy.toml")
	if err := os.WriteFile(p, []byte("[[rule]]\nid=\"no-ls\"\nmatch=[\"ls\"]\ndecision=\"deny\"\nmessage=\"m\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := adapter.NewRegistry(claude.New())
	if err != nil {
		t.Fatal(err)
	}
	r := Eval(context.Background(), reg, "claude", p, strings.NewReader(bashPayload))
	if r.Failure != nil || r.Verdict.RuleID != "no-ls" {
		t.Fatalf("pinned policy not used: %+v", r)
	}
}

func TestEvalDeniesUnknownCLI(t *testing.T) {
	reg, err := adapter.NewRegistry(claude.New())
	if err != nil {
		t.Fatal(err)
	}
	r := Eval(context.Background(), reg, "nope", "", strings.NewReader(bashPayload))
	if r.Failure == nil || r.Verdict.Decision != hooks.Deny {
		t.Fatalf("unknown CLI must deny: %+v", r)
	}
}

func TestRender(t *testing.T) {
	exitCode := adapter.HooksSpec{Contract: adapter.HooksExitCode}
	claudeSpec := adapter.HooksSpec{Contract: adapter.HooksExitCode, AskJSON: true}
	jsonSpec := adapter.HooksSpec{Contract: adapter.HooksJSON}
	verdict := func(d hooks.Decision) Result {
		return Result{Verdict: hooks.Verdict{Decision: d, RuleID: "r", Message: "why"}}
	}
	broken := failed(errors.New("boom"))
	cases := []struct {
		name               string
		spec               adapter.HooksSpec
		r                  Result
		strict             bool
		exit               int
		stdout, stderrPart string
	}{
		{"exit allow", exitCode, verdict(hooks.Allow), false, 0, "", ""},
		{"exit deny", exitCode, verdict(hooks.Deny), false, 2, "", "why"},
		{"exit failure", exitCode, broken, false, 2, "", "boom"},
		{"exit ask warns", exitCode, verdict(hooks.Ask), false, 0, "", "warning"},
		{"exit ask strict", exitCode, verdict(hooks.Ask), true, 2, "", "strict"},
		{"claude ask is native", claudeSpec, verdict(hooks.Ask), false, 0, `"permissionDecision":"ask"`, ""},
		{"claude ask strict denies", claudeSpec, verdict(hooks.Ask), true, 2, "", "strict"},
		{"claude deny", claudeSpec, verdict(hooks.Deny), false, 2, "", "why"},
		{"json allow", jsonSpec, verdict(hooks.Allow), false, 0, `"decision":"allow"`, ""},
		{"json ask", jsonSpec, verdict(hooks.Ask), false, 0, `"decision":"ask"`, ""},
		{"json ask strict denies", jsonSpec, verdict(hooks.Ask), true, 0, `"decision":"deny"`, ""},
		{"json deny", jsonSpec, verdict(hooks.Deny), false, 0, `"decision":"deny"`, ""},
		{"json failure denies", jsonSpec, broken, false, 0, `"decision":"deny"`, ""},
	}
	for _, c := range cases {
		exit, stdout, stderr := Render(c.spec, c.r, c.strict)
		if exit != c.exit {
			t.Errorf("%s: exit %d, want %d", c.name, exit, c.exit)
		}
		if c.stdout == "" && stdout != "" || !strings.Contains(stdout, c.stdout) {
			t.Errorf("%s: stdout %q, want %q", c.name, stdout, c.stdout)
		}
		if !strings.Contains(stderr, c.stderrPart) {
			t.Errorf("%s: stderr %q, want it to contain %q", c.name, stderr, c.stderrPart)
		}
	}
}

// A stdin that never closes must still be answered with a deny before the
// vendor's timeout would let the tool run.
func TestServeDeniesWhenStdinNeverCloses(t *testing.T) {
	reg, err := adapter.NewRegistry(claude.New(), antigravity.New())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cli      string
		wantExit int
		inStdout string
		inStderr string
	}{
		{"claude", 2, "", "hook-error"},
		{"antigravity", 0, `"decision":"deny"`, ""},
	} {
		pr, pw := io.Pipe()
		var stdout, stderr strings.Builder
		start := time.Now()
		exit := serve(context.Background(), reg, tc.cli, "", pr, &stdout, &stderr, 100*time.Millisecond)
		_ = pw.Close()
		if time.Since(start) > 5*time.Second {
			t.Errorf("%s: answered after %s", tc.cli, time.Since(start))
		}
		if exit != tc.wantExit || !strings.Contains(stdout.String(), tc.inStdout) || !strings.Contains(stderr.String(), tc.inStderr) {
			t.Errorf("%s: exit=%d stdout=%q stderr=%q", tc.cli, exit, stdout.String(), stderr.String())
		}
	}
}

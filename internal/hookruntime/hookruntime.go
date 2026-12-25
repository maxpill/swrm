// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package hookruntime executes one PreToolUse hook invocation end-to-end:
// read the payload from stdin, look up the adapter's hook protocol, load
// the canonical policy, evaluate it, and respond in the right on-wire
// shape. It exists so cmd/swrm stays a thin argument parser.
package hookruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// Result is the on-wire answer one hook call produces. The runtime maps it
// to the vendor's native protocol (exit codes or JSON).
type Result struct {
	// Verdict is the policy decision. Allow with no rule means "the payload
	// was not a recognized command call".
	Verdict hooks.Verdict
	// Failure, when non-nil, is an I/O, payload or policy-load fault. The
	// verdict is then a deny carrying the fault: a guard that cannot read its
	// policy must not wave commands through, and Claude Code hides stderr on
	// exit 0.
	Failure error
}

// Eval runs the policy at policyPath against the payload for one hook call;
// an empty policyPath means the default store's. The adapter is looked up by
// ID and supplies its HooksSpec so this code never names a vendor directly.
//
// A missing policy file denies. The hook is only wired while the policy has
// rules, so a missing file here means the path resolved somewhere else — a
// profile launch with its own $HOME, or a different SWRM_HOME — never "no
// policy".
func Eval(ctx context.Context, reg adapter.Registry, cliID, policyPath string, stdin io.Reader) Result {
	a, ok := reg.ByID(cliID)
	if !ok {
		return failed(fmt.Errorf("unknown CLI %q", cliID))
	}
	t := a.ConfigTargets()
	payload, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil {
		return failed(err)
	}
	cmd, ok, err := hooks.ExtractCommand(t.Hooks.Payload, payload)
	if err != nil {
		return failed(err)
	}
	if !ok {
		return Result{Verdict: hooks.Verdict{Decision: hooks.Allow}}
	}
	if policyPath == "" {
		policyPath = store.Default().HookPolicyPath()
	}
	data, err := os.ReadFile(policyPath)
	if err != nil {
		return failed(fmt.Errorf("policy %s unreadable (%w) — run `swrm sync`", policyPath, err))
	}
	policy, err := hooks.Parse(data)
	if err != nil {
		return failed(fmt.Errorf("policy load: %s: %w", policyPath, err))
	}
	return Result{Verdict: policy.Evaluate(cliID, cmd)}
}

func failed(err error) Result {
	return Result{
		Verdict: hooks.Verdict{Decision: hooks.Deny, RuleID: "hook-error", Message: err.Error()},
		Failure: err,
	}
}

// Render maps a result to the vendor's native answer. Antigravity gets a JSON
// decision on stdout. Claude and Codex deny with exit 2 and the reason on
// stderr; an ask is Claude's permissionDecision JSON where the CLI honours it
// (AskJSON) — Codex rejects it — and otherwise a warning, or a deny under
// strict. Every failure denies, on every contract.
func Render(t adapter.HooksSpec, r Result, strict bool) (exit int, stdout, stderr string) {
	if t.Contract == adapter.HooksJSON {
		decision := r.Verdict.Decision
		if r.Failure != nil || strict && decision == hooks.Ask {
			decision = hooks.Deny
		}
		out := map[string]string{"decision": string(decision)}
		if r.Verdict.Message != "" {
			out["reason"] = r.Verdict.Message
		}
		data, _ := json.Marshal(out)
		return 0, string(data) + "\n", ""
	}
	switch r.Verdict.Decision {
	case hooks.Deny:
		return 2, "", fmt.Sprintf("swrm guard [%s]: %s\n", r.Verdict.RuleID, r.Verdict.Message)
	case hooks.Ask:
		if strict {
			return 2, "", fmt.Sprintf("swrm guard [%s] (strict): %s\n", r.Verdict.RuleID, r.Verdict.Message)
		}
		if t.AskJSON {
			data, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "ask",
				"permissionDecisionReason": fmt.Sprintf("swrm guard [%s]: %s", r.Verdict.RuleID, r.Verdict.Message),
			}})
			return 0, string(data) + "\n", ""
		}
		return 0, "", fmt.Sprintf("swrm guard [%s] warning: %s\n", r.Verdict.RuleID, r.Verdict.Message)
	}
	return 0, "", ""
}

// hookDeadline is how long a hook may take before it denies on its own; the
// vendor kills it at 15 s and then runs the tool.
var hookDeadline = 10 * time.Second

// Execute is the cmd-side entry point: evaluate, answer, exit.
func Execute(ctx context.Context, reg adapter.Registry, cliID, policyPath string) {
	os.Exit(serve(ctx, reg, cliID, policyPath, os.Stdin, os.Stdout, os.Stderr, hookDeadline))
}

// serve writes exactly one answer and returns the exit code: the evaluation's,
// or a failure deny if it outlasts the deadline.
func serve(ctx context.Context, reg adapter.Registry, cliID, policyPath string, stdin io.Reader, stdout, stderr io.Writer, deadline time.Duration) int {
	a, ok := reg.ByID(cliID)
	if !ok {
		_, _ = fmt.Fprintf(stderr, "swrm hook: unknown CLI %q\n", cliID)
		return 2
	}
	done := make(chan Result, 1)
	go func() { done <- Eval(ctx, reg, cliID, policyPath, stdin) }()
	var r Result
	select {
	case r = <-done:
	case <-time.After(deadline):
		r = failed(fmt.Errorf("hook did not finish within %s", deadline))
	}
	exit, out, errOut := Render(a.ConfigTargets().Hooks, r, os.Getenv("SWRM_HOOK_STRICT") == "1")
	_, _ = io.WriteString(stdout, out)
	_, _ = io.WriteString(stderr, errOut)
	return exit
}

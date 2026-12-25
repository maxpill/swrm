// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// runStdin is h.run with scripted stdin, for commands that read a payload or
// a confirmation.
func (h *Home) runStdin(stdin string, args ...string) (stdout, stderr string, code int) {
	return h.runEnv(nil, stdin, args...)
}

// runEnv is runStdin with extra environment, for the fakes that report what
// they were asked to do through a file.
func (h *Home) runEnv(extraEnv []string, stdin string, args ...string) (stdout, stderr string, code int) {
	h.t.Helper()
	bin, err := swrmBinary()
	if err != nil {
		h.t.Fatalf("build swrm: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(h.env(), extraEnv...)
	cmd.Dir = h.Root
	cmd.Stdin = strings.NewReader(stdin)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &outBuf, &errBuf
	err = cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		h.t.Fatalf("run %v: %v\nstderr: %s", args, err, errBuf.String())
	}
	return outBuf.String(), errBuf.String(), code
}

func TestVersionPrintsSelf(t *testing.T) {
	h := newHome(t)
	out := h.mustRun("version")
	if !strings.HasPrefix(out, "swrm ") {
		t.Errorf("version = %q", out)
	}
}

// The hook runtime is what stands between a CLI and `rm -rf /` — its verdict
// contract is worth an end-to-end pin per decision.
func TestHookExecVerdicts(t *testing.T) {
	h := newHome(t)
	policy := `[[rule]]
id = "no-nuke"
match = ["rm -rf /"]
decision = "deny"
message = "blocked by policy"
`
	h.write(".config/swrm/store/hooks/policy.toml", policy)

	payload := func(cmd string) string {
		return `{"tool_name":"Bash","tool_input":{"command":"` + cmd + `"}}`
	}
	if _, errOut, code := h.runStdin(payload("ls -la"), "hook", "exec", "--cli", "claude"); code != 0 {
		t.Errorf("allowed command blocked: exit %d, %s", code, errOut)
	}
	if _, errOut, code := h.runStdin(payload("rm -rf /"), "hook", "exec", "--cli", "claude"); code == 0 {
		t.Error("denied command allowed")
	} else if !strings.Contains(errOut, "blocked by policy") {
		t.Errorf("deny gave no reason: %q", errOut)
	}

	// Antigravity speaks JSON, not exit codes.
	out, _, _ := h.runStdin(
		`{"toolCall":{"args":{"CommandLine":"rm -rf /"}}}`,
		"hook", "exec", "--cli", "antigravity")
	if !strings.Contains(out, `"decision":"deny"`) {
		t.Errorf("antigravity verdict = %q", out)
	}

	// A garbage payload fails closed with the reason on stderr: exit 0 would
	// wave commands through unchecked, and Claude Code hides stderr on exit 0.
	if _, errOut, code := h.runStdin("not json", "hook", "exec", "--cli", "claude"); code != 2 || !strings.Contains(errOut, "invalid hook payload") {
		t.Errorf("unparseable payload: exit %d, %q; want exit 2 with the reason", code, errOut)
	}
	// Claude treats any exit but 2 as "run the tool anyway".
	if _, _, code := h.runStdin(payload("ls"), "hook", "exec"); code != 2 {
		t.Errorf("bad usage: exit %d, want 2", code)
	}
	if _, _, code := h.runStdin(payload("ls"), "hook", "exec", "--cli", "nope"); code != 2 {
		t.Errorf("unknown CLI: exit %d, want 2", code)
	}
	// A pinned policy path that resolves nowhere denies.
	if _, errOut, code := h.runStdin(payload("ls -la"), "hook", "exec", "--cli", "claude", "--policy", "/nonexistent/policy.toml"); code != 2 {
		t.Errorf("missing pinned policy: exit %d, %q; want 2", code, errOut)
	}
}

// Claude has a native ask, answered as JSON on stdout.
func TestHookExecAskIsNativeOnClaude(t *testing.T) {
	h := newHome(t)
	h.write(".config/swrm/store/hooks/policy.toml", `[[rule]]
id = "ask-curl"
match = ["curl *"]
decision = "ask"
message = "network call"
`)
	out, _, code := h.runStdin(`{"tool_input":{"command":"curl https://x"}}`, "hook", "exec", "--cli", "claude")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"ask"`) {
		t.Errorf("claude ask: exit %d, stdout %q", code, out)
	}
}

func TestSelfUpdateRespectsOffline(t *testing.T) {
	h := newHome(t)
	_, errOut, code := h.run("self-update")
	if code == 0 {
		t.Error("self-update exited 0 offline")
	}
	if !strings.Contains(errOut, "SWRM_OFFLINE") {
		t.Errorf("refusal doesn't name the cause: %q", errOut)
	}
}

func TestSyncAutoFlagIsExclusive(t *testing.T) {
	h := newHome(t)
	_, errOut, code := h.run("sync", "--auto=off", "--dry-run")
	if code == 0 {
		t.Error("--auto combined with --dry-run exited 0")
	}
	if !strings.Contains(errOut, "--auto") {
		t.Errorf("error doesn't explain the flag conflict: %q", errOut)
	}
	if out := h.mustRun("sync", "--auto=off"); !strings.Contains(out, "off") {
		t.Errorf("sync --auto=off output = %q", out)
	}
}

func TestTrashRestoreUnknownID(t *testing.T) {
	h := newHome(t)
	_, errOut, code := h.run("trash", "restore", "not-a-real-id")
	if code == 0 {
		t.Error("restoring a nonexistent trash entry exited 0")
	}
	if errOut == "" {
		t.Error("no error message for a bad restore id")
	}
}

func TestWizardUnknownStepFails(t *testing.T) {
	h := newHome(t)
	_, errOut, code := h.run("wizard", "--step", "definitely-not-a-step")
	if code == 0 {
		t.Error("unknown wizard step exited 0")
	}
	if !strings.Contains(errOut, "unknown step") {
		t.Errorf("error = %q", errOut)
	}
}

// Export renders any CLI's session to speaker-attributed markdown; the
// fixture claude session round-trips through the real binary.
func TestExportRendersASession(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "please fix the pricing table")
	h.mustRun("sessions") // warm the cache export resolves against

	out := h.mustRun("export", "claude/aaaa-1111", "-o", "-")
	for _, want := range []string{"- cli: claude", "## You", "please fix the pricing table"} {
		if !strings.Contains(out, want) {
			t.Errorf("export missing %q:\n%s", want, out)
		}
	}

	// Default mode writes a slugged file into the working directory.
	out = h.mustRun("export", "claude/aaaa-1111")
	path := strings.TrimSpace(out)
	if !strings.HasPrefix(path, "claude-") || !strings.HasSuffix(path, ".md") {
		t.Fatalf("unexpected filename %q", path)
	}
	if !fileExists(h.path(path)) {
		t.Errorf("printed %q but wrote nothing there", path)
	}
	if st, err := os.Stat(h.path(path)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("exported transcript mode = %v (%v), want 0600", st.Mode().Perm(), err)
	}
	// A second export to the same name must not silently replace the first.
	if _, _, code := h.run("export", "claude/aaaa-1111"); code == 0 {
		t.Error("exporting over an existing file exited 0")
	}
	// -f over a world-readable file must not leave the transcript readable.
	if err := os.Chmod(h.path(path), 0o644); err != nil {
		t.Fatal(err)
	}
	h.mustRun("export", "claude/aaaa-1111", "-f")
	if st, err := os.Stat(h.path(path)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("transcript exported with -f over a 0644 file has mode %v (%v), want 0600", st.Mode().Perm(), err)
	}

	_, _, code := h.run("export", "claude/nope-nope")
	if code == 0 {
		t.Error("exporting an unknown session exited 0")
	}
	_, _, code = h.run("export")
	if code == 0 {
		t.Error("export without a target exited 0")
	}
}

func TestConfigExportRefusesToOverwriteWithoutForce(t *testing.T) {
	h := newHome(t)
	out := h.path("bundle.json")
	h.mustRun("config", "export", "-o", out, "--yes")
	if _, _, code := h.run("config", "export", "-o", out, "--yes"); code == 0 {
		t.Error("config export over an existing file exited 0")
	}
	h.mustRun("config", "export", "-o", out, "--yes", "-f")
	if st, err := os.Stat(out); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("bundle mode = %v (%v), want 0600", st.Mode().Perm(), err)
	}
}

// A recorded escape sequence in a turn must not reach the terminal through
// `swrm fork --list`.
func TestForkListStripsControlSequences(t *testing.T) {
	h := newHome(t)
	h.seedCodex("cccc-3333", "copy \x1b]52;c;aGk=\x07this \x1b[2Jplease")
	h.mustRun("sessions")
	out := h.mustRun("fork", "codex/cccc-3333", "--list")
	if !strings.Contains(out, "copy") || strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("fork --list output = %q", out)
	}
}

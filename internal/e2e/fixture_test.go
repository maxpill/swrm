// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/testenv"
)

// fakeBinDir builds the fake CLI once and symlinks it under every vendor
// name, so binary detection finds it. Shared across tests in the package —
// building it per test dominates the runtime.
var fakeBinDir = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "swrm-fakecli-*")
	if err != nil {
		return "", err
	}
	fakeBuildDir = dir
	bin := filepath.Join(dir, "fakecli")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/maxpill/swrm/internal/e2e/fakecli").CombinedOutput()
	if err != nil {
		return "", &buildError{out: string(out), err: err}
	}
	// gh is not a vendor CLI, but it is shelled out to the same way and gets
	// the same seam — one fake binary for everything beats a per-feature
	// override env var only one command would ever read.
	for _, name := range []string{"claude", "codex", "cursor-agent", "opencode", "agy", "gh"} {
		if err := os.Symlink(bin, filepath.Join(dir, name)); err != nil {
			return "", err
		}
	}
	return dir, nil
})

// TestMain removes the shared build dirs, which no single test owns — each
// run otherwise leaks ~30MB into $TMPDIR.
func TestMain(m *testing.M) {
	code := m.Run()
	_ = os.RemoveAll(fakeBuildDir)
	_ = os.RemoveAll(swrmBuildDir)
	os.Exit(code)
}

// Each is written once, inside its builder; empty means never built.
var fakeBuildDir, swrmBuildDir string

type buildError struct {
	out string
	err error
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + e.out }

// swrmBinary builds the CLI once per test run. Building per test dominates
// everything else in the package.
var swrmBinary = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "swrm-bin-*")
	if err != nil {
		return "", err
	}
	swrmBuildDir = dir
	bin := filepath.Join(dir, "swrm")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/maxpill/swrm/cmd/swrm").CombinedOutput()
	if err != nil {
		return "", &buildError{out: string(out), err: err}
	}
	return bin, nil
})

// Home is a synthetic HOME laid out like a real machine's, so the CLI can be
// exercised end to end without any vendor CLI installed and without touching
// the developer's own config.
type Home struct {
	t    *testing.T
	Root string
	// binDir holds the fake vendor CLIs. Without them the adapters find nothing installed, and sync and doctor do nothing.
	binDir string
}

func newHome(t *testing.T) *Home {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir, err := fakeBinDir()
	if err != nil {
		t.Fatalf("build fakecli: %v", err)
	}
	return &Home{t: t, Root: t.TempDir(), binDir: dir}
}

// newBareHome is a machine with no agentic CLI installed at all.
func newBareHome(t *testing.T) *Home {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the binary")
	}
	return &Home{t: t, Root: t.TempDir(), binDir: t.TempDir()}
}

func (h *Home) path(parts ...string) string {
	return filepath.Join(append([]string{h.Root}, parts...)...)
}

// write creates a file and its parents.
func (h *Home) write(rel, body string) string {
	h.t.Helper()
	full := h.path(rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		h.t.Fatal(err)
	}
	return full
}

// env is the environment that redirects every path swrm reads into the
// fixture. Missing any one of these would let a test read the real machine.
func (h *Home) env() []string {
	// PATH is binDir plus the system dirs only, so a test never runs a vendor
	// CLI the developer happens to have installed.
	return append(testenv.Filtered(os.Environ()),
		"PATH="+h.binDir+string(os.PathListSeparator)+"/usr/bin:/bin:/usr/sbin:/sbin",
		"HOME="+h.Root,
		"SWRM_HOME="+h.path(".config", "swrm"),
		"CLAUDE_CONFIG_DIR="+h.path(".claude"),
		"CODEX_HOME="+h.path(".codex"),
		"XDG_DATA_HOME="+h.path(".local", "share"),
		"XDG_CONFIG_HOME="+h.path(".config"),
		"SWRM_OFFLINE=1",         // never fetch the pricing table
		"SWRM_NO_DETECT_CACHE=1", // don't inherit a real detect cache
		"NO_COLOR=1",
	)
}

// run executes swrm against the fixture home and returns stdout, stderr and
// the exit code.
func (h *Home) run(args ...string) (stdout, stderr string, code int) {
	h.t.Helper()
	bin, err := swrmBinary()
	if err != nil {
		h.t.Fatalf("build swrm: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = h.env()
	cmd.Dir = h.Root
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

// mustRun fails the test if the command exits non-zero.
func (h *Home) mustRun(args ...string) string {
	h.t.Helper()
	out, errOut, code := h.run(args...)
	if code != 0 {
		h.t.Fatalf("swrm %v exited %d\nstdout: %s\nstderr: %s", args, code, out, errOut)
	}
	return out
}

// seedClaude writes a Claude Code transcript with the given user text and
// one priced assistant response.
func (h *Home) seedClaude(project, id, userText string) {
	h.t.Helper()
	h.seedClaudeIn(project, id, "/w/"+project, userText)
}

// seedClaudeIn is seedClaude with the transcript's working directory.
func (h *Home) seedClaudeIn(project, id, cwd, userText string) {
	h.t.Helper()
	lines := []string{
		jsonLine(map[string]any{
			"type": "user", "cwd": cwd, "timestamp": "2026-08-01T10:00:00Z",
			"message": map[string]any{"role": "user", "content": userText},
		}),
		jsonLine(map[string]any{
			"type": "assistant", "requestId": "req-" + id, "timestamp": "2026-08-01T10:00:05Z",
			"message": map[string]any{
				"id": "msg-" + id, "model": "claude-opus-4",
				"content": []any{map[string]any{"type": "text", "text": "understood"}},
				"usage":   map[string]any{"input_tokens": 1_000_000, "output_tokens": 100_000},
			},
		}),
	}
	h.write(filepath.Join(".claude", "projects", project, id+".jsonl"), joinLines(lines))
}

// seedCodex writes a Codex rollout with a session header and token usage.
func (h *Home) seedCodex(id, userText string) {
	h.t.Helper()
	lines := []string{
		jsonLine(map[string]any{
			"timestamp": "2026-08-01T11:00:00Z", "type": "session_meta",
			"payload": map[string]any{"session_id": id, "cwd": "/w/codexproj", "model_provider": "openai"},
		}),
		jsonLine(map[string]any{
			"timestamp": "2026-08-01T11:00:01Z", "type": "response_item",
			"payload": map[string]any{"type": "message", "role": "user",
				"content": []any{map[string]any{"type": "input_text", "text": userText}}},
		}),
		jsonLine(map[string]any{
			"timestamp": "2026-08-01T11:00:02Z", "type": "turn_context",
			"payload": map[string]any{"model": "gpt-5"},
		}),
		jsonLine(map[string]any{
			"timestamp": "2026-08-01T11:00:03Z", "type": "event_msg",
			"payload": map[string]any{"type": "token_count", "info": map[string]any{
				"total_token_usage": map[string]any{
					"input_tokens": 2_000_000, "cached_input_tokens": 500_000, "output_tokens": 200_000},
			}},
		}),
	}
	h.write(filepath.Join(".codex", "sessions", "2026", "08", "01", "rollout-"+id+".jsonl"), joinLines(lines))
}

// seedSkill adds a skill to the canonical store.
func (h *Home) seedSkill(name string) {
	h.t.Helper()
	h.write(filepath.Join(".config", "swrm", "store", "skills", name, "SKILL.md"),
		"---\nname: "+name+"\ndescription: fixture skill\n---\n\nBody.\n")
}

func jsonLine(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func joinLines(lines []string) string { return strings.Join(lines, "\n") + "\n" }

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func chmod(path string, mode os.FileMode) error { return os.Chmod(path, mode) }

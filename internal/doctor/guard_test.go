// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

func syncedClaudeHooks(t *testing.T) (store.Layout, *store.Lock, adapter.ConfigTargets, string) {
	t.Helper()
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"no-rm-rf\"\ndecision = \"deny\"\nmatch = [\"rm -rf *\"]\n")
	targets := adapter.ConfigTargets{Hooks: adapter.HooksSpec{
		ConfigPath: filepath.Join(t.TempDir(), "settings.json"),
		Contract:   adapter.HooksExitCode,
	}}
	bin := fakeBinary(t)
	payload, _, _, err := l.SyncHooks("claude", targets, bin, false)
	if err != nil {
		t.Fatal(err)
	}
	lock := &store.Lock{}
	lock.Record("claude", "hooks", targets.Hooks.ConfigPath, payload)
	return l, lock, targets, bin
}

// A stale matcher must warn: the hook command alone does not prove every tool is guarded.
func TestHooksEntryWithAStaleMatcherWarns(t *testing.T) {
	l, lock, targets, bin := syncedClaudeHooks(t)
	if got := hooksCheck(l, lock, "claude", targets, bin); got.Status != OK {
		t.Fatalf("freshly synced: %+v", got)
	}
	data, err := os.ReadFile(targets.Hooks.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	stale := strings.Replace(string(data), `"Bash|Monitor"`, `"Bash"`, 1)
	if stale == string(data) {
		t.Fatalf("no matcher to edit in %s", data)
	}
	if err := os.WriteFile(targets.Hooks.ConfigPath, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	got := hooksCheck(l, lock, "claude", targets, bin)
	if got.Status != Warn || got.Treatment != TreatmentSync || !strings.Contains(got.Detail, "swrm sync") {
		t.Errorf("matcher Bash: %+v", got)
	}
}

func writeSettings(t *testing.T, dir, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// disableAllHooks turns swrm's guard off in that home without a word, and
// allowManagedHooksOnly does the same from managed settings, the only place
// Claude Code reads it.
func TestHooksTurnedOffInClaudeSettingsWarn(t *testing.T) {
	l := doctorLayout(t)
	writePolicy(t, l, "[[rule]]\nid = \"no-rm-rf\"\ndecision = \"deny\"\nmatch = [\"rm -rf *\"]\n")
	root := t.TempDir()
	off := filepath.Join(root, "off")
	writeSettings(t, off, `{"disableAllHooks": true}`)
	userOnly := filepath.Join(root, "user-only")
	writeSettings(t, userOnly, `{"allowManagedHooksOnly": true}`)
	fine := filepath.Join(root, "fine")
	writeSettings(t, fine, `{"disableAllHooks": false}`)
	managed := writeSettings(t, filepath.Join(root, "managed"), `{"allowManagedHooksOnly": true}`)

	got := hooksDisabledChecks(l, []string{off, userOnly, fine, filepath.Join(root, "missing")}, managed)
	if len(got) != 2 {
		t.Fatalf("got %+v, want the disabled home and the managed file", got)
	}
	if got[0].Status != Warn || !strings.Contains(got[0].Detail, filepath.Join(off, "settings.json")) || !strings.Contains(got[0].Detail, "disableAllHooks") {
		t.Errorf("home: %+v", got[0])
	}
	if got[1].Status != Warn || !strings.Contains(got[1].Detail, managed) || !strings.Contains(got[1].Detail, "allowManagedHooksOnly") {
		t.Errorf("managed: %+v", got[1])
	}

	writePolicy(t, l, "")
	if got := hooksDisabledChecks(l, []string{off}, managed); len(got) != 0 {
		t.Errorf("no guard rules, nothing to warn about: %+v", got)
	}
}

type hangingCLI struct {
	adapter.Adapter
}

func (hangingCLI) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "hang", Binary: "swrm-no-such-binary"}
}

func (hangingCLI) Detect(ctx context.Context) (adapter.Detection, error) {
	<-ctx.Done()
	return adapter.Detection{}, ctx.Err()
}

// A version check that never returns must not hang doctor.
func TestRunBoundsDetection(t *testing.T) {
	l := doctorLayout(t)
	saved := adapter.All()
	adapter.Register(hangingCLI{})
	t.Cleanup(func() { adapter.Reset(saved) })
	defer func(d time.Duration) { detectTimeout = d }(detectTimeout)
	detectTimeout = 50 * time.Millisecond

	done := make(chan []Check, 1)
	go func() { done <- Run(context.Background(), l) }()
	select {
	case checks := <-done:
		for _, c := range checks {
			if c.CLI == "hang" && c.Name == "installed" {
				return
			}
		}
		t.Error("no installed row for the CLI that timed out")
	case <-time.After(10 * time.Second):
		t.Fatal("doctor still waiting on a version check")
	}
}

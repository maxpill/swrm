// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestWriteVendorFileRefusesAChangedFileAndKeepsLinksAndModes(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "link.json")
	if err := os.WriteFile(real, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := writeVendorFile(link, "other", []byte("new"), 0o644); !errors.Is(err, ErrFileChanged) {
		t.Fatalf("a changed file was replaced: %v", err)
	}
	if got, _ := os.ReadFile(real); string(got) != "old" {
		t.Fatalf("file touched: %q", got)
	}
	if err := writeVendorFile(link, "old", []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Lstat(link)
	if st.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
	if got, _ := os.ReadFile(real); string(got) != "new" {
		t.Errorf("not written through the link: %q", got)
	}
	if st, _ := os.Stat(real); st.Mode().Perm() != 0o600 {
		t.Errorf("mode loosened to %v", st.Mode().Perm())
	}
	missing := filepath.Join(dir, "none.json")
	if err := writeVendorFile(missing, "", []byte("x"), 0o600); err != nil {
		t.Errorf("a file absent at read time and now: %v", err)
	}
}

// A CLI writing between swrm's read and its rename must not lose that write:
// swrm starts over once, then leaves the file for the next sync.
func TestSyncMCPKeepsAWriteMadeBetweenReadAndRename(t *testing.T) {
	for _, always := range []bool{false, true} {
		l, spec := keepEnvSpec(t)
		saveDef(t, l, MCPDef{Command: "srv"})
		path := spec.MCP.Path
		writeFile(t, path, `{"mcpServers":{},"theirs":1}`)
		calls := 0
		beforeVendorWrite = func(p string) {
			calls++
			if p == path && (always || calls == 1) {
				writeFile(t, path, `{"mcpServers":{},"theirs":`+string(rune('1'+calls))+`}`)
			}
		}
		_, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false)
		beforeVendorWrite = nil
		got, _ := os.ReadFile(path)
		if always {
			if !errors.Is(err, ErrFileChanged) || strings.Contains(string(got), "srv") {
				t.Errorf("busy file: err=%v file=%s", err, got)
			}
			continue
		}
		if err != nil || !strings.Contains(string(got), "srv") || !strings.Contains(string(got), `"theirs": 2`) {
			t.Errorf("retry: err=%v file=%s", err, got)
		}
	}
}

// Claude's `#` shortcut writes CLAUDE.md/AGENTS.md while a sync may be writing
// the managed block: swrm starts over once, then leaves it with a Note.
func TestSyncRulesKeepsAWriteMadeBetweenReadAndRename(t *testing.T) {
	for _, always := range []bool{false, true} {
		syncEnv(t)
		l := testLayout(t)
		dir := t.TempDir()
		primary, target := filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, "AGENTS.md")
		writeFile(t, primary, "# rules\n")
		writeFile(t, target, "# mine\n")
		reg := adapter.MustNewRegistry(
			fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{RulesFile: primary, RulesStrategy: adapter.ManagedBlock}},
			fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{RulesFile: target, RulesStrategy: adapter.ManagedBlock}},
		)
		calls := 0
		beforeVendorWrite = func(p string) {
			if p != target {
				return
			}
			calls++
			if always || calls == 1 {
				data, _ := os.ReadFile(target)
				writeFile(t, target, string(data)+"- remembered "+string(rune('0'+calls))+"\n")
			}
		}
		rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
		beforeVendorWrite = nil
		if err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(target)
		if always {
			if len(rep.Errs) > 0 || !strings.Contains(strings.Join(rep.Notes, "\n"), ErrFileChanged.Error()) || strings.Contains(string(got), MarkdownMarkers.Start) {
				t.Errorf("busy file: errs=%v notes=%v file=%s", rep.Errs, rep.Notes, got)
			}
			continue
		}
		if len(rep.Errs) > 0 || !strings.Contains(string(got), "- remembered 1") || !strings.Contains(string(got), "# rules") {
			t.Errorf("retry: errs=%v file=%s", rep.Errs, got)
		}
	}
}

// A CLI writing while swrm fsyncs its temp file must not lose that write.
func TestWriteVendorFileComparesRightBeforeTheRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claude.json")
	writeFile(t, path, "old")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if tmp, _ := filepath.Glob(filepath.Join(dir, ".swrm-*")); len(tmp) > 0 {
				_ = os.WriteFile(path, []byte("theirs"), 0o644)
				return
			}
		}
	}()
	err := writeVendorFile(path, "old", make([]byte, 32<<20), 0o644)
	<-done
	if got, _ := os.ReadFile(path); string(got) != "theirs" {
		t.Errorf("the CLI's write was lost (err = %v, %d bytes in the file)", err, len(got))
	}
	if tmp, _ := filepath.Glob(filepath.Join(dir, ".swrm-*")); len(tmp) > 0 {
		t.Errorf("temp files left: %v", tmp)
	}
}

// An agent edits MEMORY.md at any time: indexing must keep its line.
func TestMemoryIndexKeepsAWriteMadeBetweenReadAndRename(t *testing.T) {
	runs := map[string]func(l Layout) error{
		"reconcile": func(l Layout) error { _, _, err := l.ReconcileIndex(false, true); return err },
		"new":       func(l Layout) error { _, err := l.NewMemory("fresh", "project", "a fresh one"); return err },
	}
	for name, run := range runs {
		for _, always := range []bool{false, true} {
			l, memDir := setupTestMemory(t)
			path := filepath.Join(memDir, "MEMORY.md")
			writeFile(t, filepath.Join(memDir, "project-late.md"), "---\nname: project-late\ndescription: late\nmetadata:\n  type: project\n---\n")
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			beforeVendorWrite = func(p string) {
				if p != real {
					return
				}
				if calls++; always || calls == 1 {
					data, _ := os.ReadFile(path)
					writeFile(t, path, string(data)+"- by the agent "+string(rune('0'+calls))+"\n")
				}
			}
			err = run(l)
			beforeVendorWrite = nil
			got, _ := os.ReadFile(path)
			if !strings.Contains(string(got), "- by the agent 1") {
				t.Errorf("%s always=%v: the agent's line was lost:\n%s", name, always, got)
			}
			if always != errors.Is(err, ErrFileChanged) {
				t.Errorf("%s always=%v: err = %v", name, always, err)
			}
			want := map[string]string{"reconcile": "(project-late.md)", "new": "(project-fresh.md)"}[name]
			if strings.Contains(string(got), want) == always {
				t.Errorf("%s always=%v: index entry %s wrong:\n%s", name, always, want, got)
			}
		}
	}
}

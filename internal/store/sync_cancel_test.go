// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A sync cut off between two CLIs leaves every file whole (old or new, never
// partial), keeps every baseline it had, and the next sync finishes the job.
func TestCancelledSyncLeavesFilesWholeAndBaselinesIntact(t *testing.T) {
	f := newItemsFixture(t)
	writeFile(t, f.l.MCPFile(), "[servers.one]\ncommand = \"a\"\n")
	writeFile(t, f.l.SkillPath("s1"), "---\nname: s1\ndescription: s\n---\nbody\n")
	writeFile(t, f.l.CommandPath("c1"), "---\ndescription: c\n---\nbody\n")
	f.sync(SyncOptions{SwrmBinary: "/usr/local/bin/swrm"})
	oldLock := mustLock(t, f.l)

	writeFile(t, f.l.MCPFile(), "[servers.one]\ncommand = \"a\"\n\n[servers.two]\ncommand = \"b\"\n")
	writeFile(t, f.l.SkillPath("s2"), "---\nname: s2\ndescription: s\n---\nbody\n")
	writeFile(t, f.l.CommandPath("c2"), "---\ndescription: c\n---\nbody\n")

	ctx, cancel := context.WithCancel(context.Background())
	beforeVendorWrite = func(string) { cancel() }
	_, err := f.l.Sync(ctx, SyncOptions{Registry: f.reg, SwrmBinary: "/usr/local/bin/swrm"})
	beforeVendorWrite = nil
	if err == nil {
		t.Fatal("the sync was not cut off")
	}

	for _, root := range []string{f.root, filepath.Dir(f.l.Root)} {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			if strings.HasPrefix(d.Name(), ".swrm-") {
				t.Errorf("temp file left behind: %s", p)
			}
			if strings.HasSuffix(p, ".json") && !strings.Contains(p, "backups") {
				data, _ := os.ReadFile(p)
				if len(strings.TrimSpace(string(data))) > 0 && !json.Valid(data) {
					t.Errorf("%s is not whole JSON:\n%s", p, data)
				}
			}
			return nil
		})
	}
	after := mustLock(t, f.l)
	for _, e := range oldLock.Entries {
		if len(e.Items) == 0 {
			continue
		}
		got, ok := after.Find(e.CLI, e.Kind, e.Path)
		if !ok || len(got.Items) < len(e.Items) {
			t.Errorf("baseline lost for %s %s %s: %d -> %d", e.CLI, e.Kind, e.Path, len(e.Items), len(got.Items))
		}
	}

	f.sync(SyncOptions{SwrmBinary: "/usr/local/bin/swrm"})
	if rep := f.sync(SyncOptions{SwrmBinary: "/usr/local/bin/swrm"}); len(rep.Lines) > 0 {
		t.Errorf("the sync after a cut-off does not settle:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/maxpill/swrm/internal/adapter"
)

func setupTestMemory(t *testing.T) (Layout, string) {
	t.Helper()
	root := t.TempDir()
	l := Layout{Root: root}
	memDir := l.MemoryDir()
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}

	memoryMD := `# Memory Index

## User

- [Ana Founder](user-founder-profile.md) — Founder profile

## Projects — active

- [Gadget](project-gadget.md) — Gadget store app

## Reference

- [LLM Stack](reference-llm-stack.md) — Reference for LLMs

## Feedback

- [Working with Ana](feedback-working-with-ana.md) — Collaboration guidelines

## Projects — dormant / parked

- [Dormant App](project-dormant.md) — Archived project
`
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte(memoryMD), 0o644); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		"user-founder-profile.md": `---
name: user-founder-profile
description: "Founder profile"
metadata:
  type: user
---

# User Founder Profile
`,
		"project-gadget.md": `---
name: project-gadget
description: "Gadget store app"
metadata:
  type: project
---

# Gadget

## Open threads

- [ ] Unfinished task
`,
		"reference-llm-stack.md": `---
name: reference-llm-stack
description: "Reference for LLMs"
metadata:
  type: reference
---

# LLM Stack
`,
		"feedback-working-with-ana.md": `---
name: feedback-working-with-ana
description: "Collaboration guidelines"
metadata:
  type: feedback
---

# Working with Ana
`,
		"project-dormant.md": `---
name: project-dormant
description: "Archived project"
metadata:
  type: project
---

# Dormant App
`,
	}

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(memDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return l, memDir
}

func TestMemoryTopics(t *testing.T) {
	l, _ := setupTestMemory(t)
	topics, err := l.MemoryTopics()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(topics) != 5 {
		t.Fatalf("expected 5 topics, got %d", len(topics))
	}

	for _, top := range topics {
		if top.Name == "" {
			t.Errorf("empty name for topic %s", top.File)
		}
		if top.Description == "" {
			t.Errorf("empty description for topic %s", top.File)
		}
		if top.Type == "" {
			t.Errorf("empty type for topic %s", top.File)
		}
		if top.Name == "project-gadget" && !top.HasOpenThreads {
			t.Errorf("expected project-gadget to have open threads")
		}
	}
}

func TestMemoryIndex(t *testing.T) {
	l, memDir := setupTestMemory(t)

	// Add an unindexed file (dangling)
	danglingPath := filepath.Join(memDir, "reference-unindexed.md")
	if err := os.WriteFile(danglingPath, []byte("---\nname: reference-unindexed\ndescription: \"test\"\nmetadata:\n  type: reference\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	indexed, missingOnDisk, dangling, err := l.MemoryIndex()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(missingOnDisk) != 0 {
		t.Errorf("expected 0 missing, got %v", missingOnDisk)
	}
	if len(dangling) != 1 || dangling[0] != "reference-unindexed.md" {
		t.Errorf("expected reference-unindexed.md in dangling, got %v", dangling)
	}
	if len(indexed) != 5 {
		t.Errorf("expected 5 indexed files, got %d", len(indexed))
	}
}

func TestCheckMemoryClean(t *testing.T) {
	l, _ := setupTestMemory(t)
	issues, err := l.CheckMemory()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(issues) != 0 {
		t.Errorf("expected 0 issues on clean setup, got: %v", issues)
	}
}

func TestCheckMemoryDetectsIssues(t *testing.T) {
	l, memDir := setupTestMemory(t)

	// Add file with mismatched name in frontmatter
	badFile := filepath.Join(memDir, "project-bad.md")
	content := `---
name: project-mismatch
description: "bad file"
metadata:
  type: project
---

# Bad
`
	if err := os.WriteFile(badFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	issues, err := l.CheckMemory()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	foundMismatch := false
	foundDangling := false
	foundMissingOpenThreads := false
	for _, iss := range issues {
		if strings.Contains(iss.Message, "does not match filename") {
			foundMismatch = true
		}
		if strings.Contains(iss.Message, "not indexed in MEMORY.md") {
			foundDangling = true
		}
		if strings.Contains(iss.Message, "missing '## Open threads'") {
			foundMissingOpenThreads = true
		}
	}

	if !foundMismatch {
		t.Errorf("failed to detect name mismatch issue")
	}
	if !foundDangling {
		t.Errorf("failed to detect unindexed file")
	}
	if !foundMissingOpenThreads {
		t.Errorf("failed to detect missing open threads on active project")
	}
}

func TestCheckMemorySizeLimits(t *testing.T) {
	l, memDir := setupTestMemory(t)
	topic := func(name, body string) {
		t.Helper()
		content := "---\nname: " + name + "\ndescription: \"x\"\nmetadata:\n  type: reference\n---\n\n" + body
		if err := os.WriteFile(filepath.Join(memDir, name+".md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(memDir, "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "archive", "here.md"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	topic("reference-big", strings.Repeat("- a short line\n", maxTopicBytes/10))
	topic("reference-long", "ok\n"+strings.Repeat("ż", maxLineRunes+1)+"\n"+strings.Repeat("ż", maxLineRunes)+"\n")
	topic("reference-links", "[a](archive/here.md) [b](archive/gone.md) [c](https://example.com/x.md)\n")

	index := filepath.Join(memDir, "MEMORY.md")
	data, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	add := "\n- [Big](reference-big.md) — " + strings.Repeat("ż", maxHookRunes) +
		"\n- [Long](reference-long.md) — " + strings.Repeat("ż", maxHookRunes+1) +
		"\n- [Links](reference-links.md) — links\n"
	if err := os.WriteFile(index, append(data, add...), 0o644); err != nil {
		t.Fatal(err)
	}

	issues, err := l.CheckMemory()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, iss := range issues {
		if iss.Severity != "warn" {
			t.Errorf("%s: severity %s, want warn", iss.File, iss.Severity)
		}
		got = append(got, iss.File+": "+iss.Message)
	}
	want := []string{
		"MEMORY.md: line 24: hook is 131 characters, over 130",
		"reference-big.md: topic is ",
		"reference-links.md: links to archive/gone.md which does not exist",
		"reference-long.md: lines over 600 characters: 9",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d issues, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("issue %d = %q, want prefix %q", i, got[i], want[i])
		}
	}

	if err := os.WriteFile(index, append(data, strings.Repeat("filler\n", maxIndexBytes/7+1)...), 0o644); err != nil {
		t.Fatal(err)
	}
	if issues, err = l.CheckMemory(); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(issues, func(i MemoryIssue) bool {
		return i.File == "MEMORY.md" && strings.HasPrefix(i.Message, "index is ")
	}) {
		t.Errorf("an oversized index was not reported: %v", issues)
	}
}

func TestNewMemory(t *testing.T) {
	l, memDir := setupTestMemory(t)

	path, err := l.NewMemory("mobile-app", "project", "New mobile app project")
	if err != nil {
		t.Fatalf("failed to create memory: %v", err)
	}

	filePath := filepath.Join(memDir, "project-mobile-app.md")
	if !SameFile(path, filePath) {
		t.Errorf("NewMemory returned %s, want %s", path, filePath)
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("file not created: %v", err)
	}

	content := string(data)
	if !strings.Contains(content, "name: project-mobile-app") {
		t.Errorf("missing name in created file: %s", content)
	}
	if !strings.Contains(content, "type: project") {
		t.Errorf("missing type in created file: %s", content)
	}
	if !strings.Contains(content, "## Open threads") {
		t.Errorf("missing open threads for project: %s", content)
	}

	// Verify MEMORY.md was updated
	memData, err := os.ReadFile(filepath.Join(memDir, "MEMORY.md"))
	if err != nil {
		t.Fatalf("failed to read MEMORY.md: %v", err)
	}
	if !strings.Contains(string(memData), "project-mobile-app.md") {
		t.Errorf("MEMORY.md not updated with new link")
	}

	// Creating again should fail with os.ErrExist
	_, err = l.NewMemory("mobile-app", "project", "Duplicate")
	if err == nil {
		t.Errorf("expected error on duplicate creation")
	}
}

func TestSyncMemory(t *testing.T) {
	l, memDir := setupTestMemory(t)

	cliDir := t.TempDir()
	targetLink := filepath.Join(cliDir, "memory-global")

	// 1. Dry run on missing target
	act, err := l.SyncMemory("testcli", targetLink, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if act.Action != "linked" {
		t.Errorf("expected 'linked', got %s", act.Action)
	}
	if _, err := os.Lstat(targetLink); !os.IsNotExist(err) {
		t.Errorf("dry-run should not create link")
	}

	// 2. Real run: creates symlink
	act, err = l.SyncMemory("testcli", targetLink, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if act.Action != "linked" {
		t.Errorf("expected 'linked', got %s", act.Action)
	}
	target, err := os.Readlink(targetLink)
	if err != nil {
		t.Fatalf("failed to read created link: %v", err)
	}
	if !SameFile(target, memDir) {
		t.Errorf("expected target %s, got %s", memDir, target)
	}

	// 3. Second run: kept
	act, err = l.SyncMemory("testcli", targetLink, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if act.Action != "kept" {
		t.Errorf("expected 'kept', got %s", act.Action)
	}

	// 4. Broken/different symlink: relinked
	_ = os.Remove(targetLink)
	_ = os.Symlink("/tmp/nonexistent-xyz", targetLink)
	act, err = l.SyncMemory("testcli", targetLink, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if act.Action != "relinked" {
		t.Errorf("expected 'relinked', got %s", act.Action)
	}

	// 5. Foreign real directory without reconcile: skipped-foreign
	foreignDir := filepath.Join(cliDir, "foreign-memory")
	if err := os.MkdirAll(foreignDir, 0o755); err != nil {
		t.Fatal(err)
	}
	act, err = l.SyncMemory("testcli", foreignDir, false, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if act.Action != "skipped-foreign" {
		t.Errorf("expected 'skipped-foreign', got %s", act.Action)
	}

	// 6. Foreign real directory with reconcile: reconciled + backup
	act, err = l.SyncMemory("testcli", foreignDir, false, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if act.Action != "reconciled" {
		t.Errorf("expected 'reconciled', got %s", act.Action)
	}
	st, err := os.Lstat(foreignDir)
	if err != nil {
		t.Fatalf("failed to stat reconciled dir: %v", err)
	}
	if st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("expected foreignDir to be replaced with symlink")
	}
}

func TestSearchMemory(t *testing.T) {
	l, _ := setupTestMemory(t)

	results, err := l.SearchMemory("Gadget")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) == 0 {
		t.Errorf("expected search results for 'Gadget'")
	}
	found := false
	for _, res := range results {
		if strings.Contains(res.Content, "Gadget") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected hit containing 'Gadget'")
	}
}

func TestReconcileIndex(t *testing.T) {
	l, memDir := setupTestMemory(t)

	// 1. Add a dangling file on disk
	extraPath := filepath.Join(memDir, "reference-extra.md")
	extraContent := `---
name: reference-extra
description: "Extra reference material"
metadata:
  type: reference
---

# Extra Reference
`
	if err := os.WriteFile(extraPath, []byte(extraContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Add a dead link to MEMORY.md
	memPath := filepath.Join(memDir, "MEMORY.md")
	memData, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatal(err)
	}
	staleMD := string(memData) + "\n- [Dead Project](project-deleted.md) — Dead\n"
	if err := os.WriteFile(memPath, []byte(staleMD), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Dry run
	added, removed, err := l.ReconcileIndex(true, true)
	if err != nil {
		t.Fatalf("dry run error: %v", err)
	}
	if len(added) != 1 || added[0] != "reference-extra.md" {
		t.Errorf("expected added reference-extra.md, got %v", added)
	}
	if len(removed) != 1 || removed[0] != "project-deleted.md" {
		t.Errorf("expected removed project-deleted.md, got %v", removed)
	}

	// Verify MEMORY.md was not modified in dry run
	afterDry, _ := os.ReadFile(memPath)
	if string(afterDry) != staleMD {
		t.Errorf("dry run should not modify MEMORY.md")
	}

	// 4. Real run
	added, removed, err = l.ReconcileIndex(false, true)
	if err != nil {
		t.Fatalf("real run error: %v", err)
	}
	if len(added) != 1 || len(removed) != 1 {
		t.Errorf("expected 1 added and 1 removed, got %v / %v", added, removed)
	}

	afterReal, _ := os.ReadFile(memPath)
	content := string(afterReal)
	if !strings.Contains(content, "reference-extra.md") {
		t.Errorf("expected reference-extra.md to be indexed in MEMORY.md: %s", content)
	}
	if strings.Contains(content, "project-deleted.md") {
		t.Errorf("expected project-deleted.md to be removed from MEMORY.md: %s", content)
	}

	// 5. Subsequent audit should be clean
	issues, err := l.CheckMemory()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(issues) != 0 {
		t.Errorf("expected 0 issues after reconcile, got %v", issues)
	}
}

func TestSyncMemoryWithoutMemoryLinksNothing(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "memory-global")
	act, err := l.SyncMemory("claude", target, false)
	if err != nil {
		t.Fatal(err)
	}
	if act.Action != "kept" {
		t.Errorf("action = %s, want kept", act.Action)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("a store without MEMORY.md must not be linked into a CLI: %v", err)
	}
}

func TestSyncMemoryDanglingStoreLinkMakesNoLoop(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	cliMem := filepath.Join(t.TempDir(), "memory-global")
	if err := os.Symlink(cliMem, l.MemoryDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.SyncMemory("claude", cliMem, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(cliMem); !os.IsNotExist(err) {
		t.Errorf("linking %s back to its own dangling store link makes a loop: %v", cliMem, err)
	}
}

func TestSyncMemoryLeavesForeignSymlink(t *testing.T) {
	l, memDir := setupTestMemory(t)
	elsewhere := t.TempDir()
	target := filepath.Join(t.TempDir(), "memory-global")
	if err := os.Symlink(elsewhere, target); err != nil {
		t.Fatal(err)
	}

	act, err := l.SyncMemory("codex", target, false)
	if err != nil {
		t.Fatal(err)
	}
	if act.Action != "skipped-foreign" {
		t.Errorf("action = %s, want skipped-foreign", act.Action)
	}
	if got, _ := os.Readlink(target); got != elsewhere {
		t.Errorf("foreign link rewritten to %s", got)
	}

	act, err = l.SyncMemory("codex", target, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if act.Action != "relinked" {
		t.Errorf("reconcile action = %s, want relinked", act.Action)
	}
	if got, _ := os.Readlink(target); !SameFile(got, memDir) {
		t.Errorf("reconciled link points to %s, want %s", got, memDir)
	}
}

func TestReconcileIndexSkipsUntypedFiles(t *testing.T) {
	l, memDir := setupTestMemory(t)
	if err := os.WriteFile(filepath.Join(memDir, "notes.md"), []byte("just notes, no frontmatter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	added, _, err := l.ReconcileIndex(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 {
		t.Errorf("untyped file indexed: %v", added)
	}
}

func TestReconcileIndexKeepsDeadLinksUnlessPruned(t *testing.T) {
	l, memDir := setupTestMemory(t)
	memPath := filepath.Join(memDir, "MEMORY.md")
	data, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatal(err)
	}
	stale := string(data) + "- [Gone](project-gone.md) — hand-written hook\n"
	if err := os.WriteFile(memPath, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	_, dead, err := l.ReconcileIndex(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(dead) != 1 || dead[0] != "project-gone.md" {
		t.Errorf("dead = %v, want [project-gone.md]", dead)
	}
	if after, _ := os.ReadFile(memPath); string(after) != stale {
		t.Error("MEMORY.md changed without prune")
	}

	if _, _, err := l.ReconcileIndex(false, true); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(memPath); strings.Contains(string(after), "project-gone.md") {
		t.Error("prune left the dead link")
	}
	backups, _ := filepath.Glob(filepath.Join(l.BackupsDir(), "*", "MEMORY.md"))
	if len(backups) != 1 {
		t.Fatalf("want one MEMORY.md backup, got %v", backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != stale {
		t.Error("backup does not hold the pre-prune MEMORY.md")
	}
}

func TestInsertIndexEntry(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{
			"blank line before next heading",
			"## User\n\n- [A](a.md) — a\n\n## Reference\n",
			"## User\n\n- [A](a.md) — a\n- [B](b.md) — b\n\n## Reference\n",
		},
		{
			"no blank line before next heading",
			"## User\n- [A](a.md) — a\n## Reference\n",
			"## User\n- [A](a.md) — a\n- [B](b.md) — b\n## Reference\n",
		},
		{
			"sub-heading is not the section",
			"### User notes\n\n## User\n\n- [A](a.md) — a\n",
			"### User notes\n\n## User\n\n- [A](a.md) — a\n- [B](b.md) — b\n",
		},
		{
			"missing section is appended",
			"# Memory Index\n",
			"# Memory Index\n\n## User\n\n- [B](b.md) — b\n",
		},
		{
			"CRLF section with a blank line before the next heading",
			"## User\r\n\r\n- [A](a.md) — a\r\n\r\n## Reference\r\n",
			"## User\r\n\r\n- [A](a.md) — a\r\n- [B](b.md) — b\r\n\r\n## Reference\r\n",
		},
		{
			"CRLF section without a blank line",
			"## User\r\n- [A](a.md) — a\r\n## Reference\r\n",
			"## User\r\n- [A](a.md) — a\r\n- [B](b.md) — b\r\n## Reference\r\n",
		},
		{
			"CRLF section at the end",
			"## User\r\n\r\n- [A](a.md) — a\r\n",
			"## User\r\n\r\n- [A](a.md) — a\r\n- [B](b.md) — b\r\n",
		},
	}
	for _, c := range cases {
		if got := insertIndexEntry(c.in, "user", "B", "b.md", "b"); got != c.want {
			t.Errorf("%s:\ngot  %q\nwant %q", c.name, got, c.want)
		}
	}
	if got := insertIndexEntry("x\n", "", "B", "b.md", "b"); got != "x\n" {
		t.Errorf("unknown type changed the index: %q", got)
	}
}

func TestNewMemorySeedsIndexAndDescription(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	path, err := l.NewMemory("first.md", "project", "")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "project-first.md" {
		t.Errorf("path = %s", path)
	}
	idx, err := os.ReadFile(filepath.Join(l.MemoryDir(), "MEMORY.md"))
	if err != nil {
		t.Fatalf("MEMORY.md not seeded: %v", err)
	}
	if !strings.Contains(string(idx), "(project-first.md)") {
		t.Errorf("topic not indexed: %s", idx)
	}
	issues, err := l.CheckMemory()
	if err != nil {
		t.Fatal(err)
	}
	for _, iss := range issues {
		if iss.Severity == "error" {
			t.Errorf("fresh topic fails the audit: %+v", iss)
		}
	}
}

func TestSearchMemoryReadsPastLongLines(t *testing.T) {
	l, memDir := setupTestMemory(t)
	body := "---\nname: reference-big\ndescription: \"big\"\nmetadata:\n  type: reference\n---\n" +
		strings.Repeat("x", 200_000) + "\nneedle after a long line\n"
	if err := os.WriteFile(filepath.Join(memDir, "reference-big.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	results, err := l.SearchMemory("needle")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Line != 8 {
		t.Errorf("results = %+v, want one hit on line 8", results)
	}
}

func TestSyncReportsForeignMemoryAsNoteAndIsIdempotent(t *testing.T) {
	syncEnv(t)
	l := Layout{Root: filepath.Join(t.TempDir(), "store")}
	if err := os.MkdirAll(l.MemoryDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.MemoryDir(), "MEMORY.md"), []byte("# Memory Index\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(t.TempDir(), "memory-global")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "memory-global")
	reg := adapter.MustNewRegistry(
		fakeSyncAdapter{id: "codex", installed: true, targets: adapter.ConfigTargets{MemoryDir: foreign}},
		fakeSyncAdapter{id: "claude", installed: true, targets: adapter.ConfigTargets{MemoryDir: linked}},
	)

	rep, err := l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range rep.Lines {
		if strings.Contains(line, "skipped-foreign") {
			t.Errorf("a standing condition is reported as a change: %q", line)
		}
	}
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, foreign) }) {
		t.Errorf("foreign memory dir missing from Notes: %v", rep.Notes)
	}
	if !slices.ContainsFunc(rep.Lines, func(l string) bool { return strings.Contains(l, "linked") }) {
		t.Errorf("first sync should link claude: %v", rep.Lines)
	}

	rep, err = l.Sync(context.Background(), SyncOptions{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range rep.Lines {
		if strings.Contains(line, "memory") {
			t.Errorf("unchanged memory reported by a second sync: %q", line)
		}
	}
}

func TestTopicTitleFromAMultibyteName(t *testing.T) {
	got := extractTopicTitle(filepath.Join(t.TempDir(), "missing.md"), "project-żółw-świat", "project")
	if got != "Żółw Świat" || !utf8.ValidString(got) {
		t.Errorf("title = %q", got)
	}
}

// `memory fix` removes only links that are gone from the file; a live link on the same line stays.
func TestReconcileIndexKeepsALineWithALiveLink(t *testing.T) {
	l, memDir := setupTestMemory(t)
	memPath := filepath.Join(memDir, "MEMORY.md")
	data, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatal(err)
	}
	topics, err := l.MemoryTopics()
	if err != nil || len(topics) == 0 {
		t.Fatal(topics, err)
	}
	live := topics[0].File
	kept := "- [Live](" + live + ") · [Gone](project-gone.md) — both\n" +
		"- [Gone](project-gone.md), see [site](https://x.example)\n"
	if err := os.WriteFile(memPath, []byte(string(data)+kept+
		"- [Gone2](project-gone2.md) and [Gone3](project-gone3.md)\n- [Gone](project-gone.md) — alone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, dead, err := l.ReconcileIndex(true, true)
	if err != nil {
		t.Fatal(err)
	}
	_, removed, err := l.ReconcileIndex(false, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dead, " ") != strings.Join(removed, " ") || strings.Join(removed, " ") != "project-gone2.md project-gone3.md" {
		t.Errorf("dry run %v, removed %v: only links gone from the file count", dead, removed)
	}
	after, _ := os.ReadFile(memPath)
	if !strings.Contains(string(after), kept) || strings.Contains(string(after), "gone2") || strings.Contains(string(after), "alone") {
		t.Errorf("MEMORY.md:\n%s", after)
	}
	// Still dead, so still reported: by sync, by the link command and by the check.
	if _, dead, _ := l.ReconcileIndex(false, false); strings.Join(dead, " ") != "project-gone.md" {
		t.Errorf("sync reports %v", dead)
	}
	rep, err := l.SyncMemoryLinks(context.Background(), SyncOptions{Registry: adapter.MustNewRegistry(fakeSyncAdapter{id: "x"})}, true)
	if err != nil || !strings.Contains(strings.Join(rep.Notes, "\n"), "project-gone.md") || len(rep.Pruned) != 0 {
		t.Errorf("memory sync: %+v %v", rep, err)
	}
}

func TestIndexHook(t *testing.T) {
	long := strings.Repeat("word ", 60)
	cases := []struct{ desc, title, want string }{
		{">-", "My Title", "My Title"},
		{"|", "My Title", "My Title"},
		{"", "My Title", "My Title"},
		{"two\n  lines\there", "T", "two lines here"},
	}
	for _, c := range cases {
		if got := indexHook(c.desc, c.title); got != c.want {
			t.Errorf("indexHook(%q) = %q, want %q", c.desc, got, c.want)
		}
	}
	got := indexHook(long, "T")
	if r := []rune(got); len(r) > 120 || !strings.HasSuffix(got, "word…") {
		t.Errorf("long hook = %q (%d runes)", got, len(r))
	}
}

func TestReconcileIndexHookIsOneShortLine(t *testing.T) {
	l, memDir := setupTestMemory(t)
	body := "---\nname: reference-blk\ndescription: >-\n  folded text\nmetadata:\n  type: reference\n---\n\n# Blk Title\n"
	if err := os.WriteFile(filepath.Join(memDir, "reference-blk.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.ReconcileIndex(false, false); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(readFile(t, filepath.Join(memDir, "MEMORY.md")), "\n") {
		if strings.Contains(line, "reference-blk.md") && strings.Contains(line, ">-") {
			t.Errorf("block scalar indicator in hook: %q", line)
		}
	}
}

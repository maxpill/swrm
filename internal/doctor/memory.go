// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

func storeMemoryCheck(l store.Layout) Check {
	if !l.MemoryActive() {
		return Check{Name: "store memory", Status: Skip, Detail: "no personal memory (no MEMORY.md)"}
	}
	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}
	st, err := os.Stat(memDir)
	if err != nil {
		if os.IsNotExist(err) {
			return Check{Name: "store memory", Status: Warn, Detail: "missing directory (~/.config/swrm/store/memory)"}
		}
		return Check{Name: "store memory", Status: Fail, Detail: err.Error()}
	}
	if !st.IsDir() {
		return Check{Name: "store memory", Status: Fail, Detail: "path is not a directory"}
	}

	topics, err := l.MemoryTopics()
	if err != nil {
		return Check{Name: "store memory", Status: Fail, Detail: err.Error()}
	}

	issues, err := l.CheckMemory()
	if err != nil {
		return Check{Name: "store memory", Status: Fail, Detail: err.Error()}
	}

	if len(issues) == 0 {
		return Check{
			Name:   "store memory",
			Status: OK,
			Detail: fmt.Sprintf("%d topics in sync, 0 issues", len(topics)),
		}
	}

	hasError := false
	for _, iss := range issues {
		if iss.Severity == "error" {
			hasError = true
			break
		}
	}
	status := Warn
	if hasError {
		status = Fail
	}
	return Check{
		Name:   "store memory",
		Status: status,
		Detail: fmt.Sprintf("%d topics, %d issues found (run `swrm memory check`)", len(topics), len(issues)),
	}
}

func memoryCheck(l store.Layout, cliID string, t adapter.ConfigTargets) Check {
	if t.MemoryDir == "" {
		return Check{CLI: cliID, Name: "memory", Status: Skip, Detail: "unsupported"}
	}
	if !l.MemoryActive() {
		return Check{CLI: cliID, Name: "memory", Status: Skip, Detail: "no personal memory"}
	}
	canonical := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}

	dirsToCheck := append([]string{t.MemoryDir}, t.LegacyMemoryDirs...)
	for _, dir := range dirsToCheck {
		if store.SameFile(canonical, dir) {
			continue
		}
		st, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return Check{
				CLI:       cliID,
				Name:      "memory",
				Status:    Warn,
				Detail:    fmt.Sprintf("missing (%s) — run swrm sync", dir),
				Treatment: TreatmentSync,
			}
		}
		if err != nil {
			return Check{CLI: cliID, Name: "memory", Status: Fail, Detail: err.Error()}
		}
		if st.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(dir)
			if err != nil {
				return Check{CLI: cliID, Name: "memory", Status: Fail, Detail: err.Error()}
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(dir), target)
			}
			if _, err := os.Stat(dir); err != nil {
				return Check{
					CLI:       cliID,
					Name:      "memory",
					Status:    Fail,
					Detail:    fmt.Sprintf("broken symlink (%s) — run swrm sync", target),
					Treatment: TreatmentSync,
				}
			}
			if filepath.Clean(target) == filepath.Clean(canonical) || store.SameFile(target, canonical) {
				continue
			}
			return Check{
				CLI:    cliID,
				Name:   "memory",
				Status: Warn,
				Detail: fmt.Sprintf("points to %s (not store) — run swrm sync --reconcile", target),
			}
		}
		return Check{
			CLI:    cliID,
			Name:   "memory",
			Status: Warn,
			Detail: fmt.Sprintf("not symlinked to store — run swrm sync --reconcile (%s)", dir),
		}
	}

	return Check{
		CLI:    cliID,
		Name:   "memory",
		Status: OK,
		Detail: fmt.Sprintf("in sync (%s)", t.MemoryDir),
	}
}

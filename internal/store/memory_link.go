// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// MemoryActive reports whether personal memory is in use: the store memory
// directory resolves to a directory holding MEMORY.md. Init creates an empty
// directory, so the directory alone is not opting in.
func (l Layout) MemoryActive() bool {
	_, ok := l.activeMemoryDir()
	return ok
}

func (l Layout) activeMemoryDir() (string, bool) {
	dir, err := filepath.EvalSymlinks(l.MemoryDir())
	if err != nil {
		return "", false
	}
	if st, err := os.Stat(filepath.Join(dir, "MEMORY.md")); err != nil || st.IsDir() {
		return "", false
	}
	return dir, true
}

// MemoryReport is what SyncMemoryLinks did, or would do.
type MemoryReport struct {
	Actions []MemoryAction
	// Indexed topics were added to MEMORY.md; Pruned dead links removed.
	Indexed, Pruned []string
	Notes           []string
	Errs            []error
}

// SyncMemoryLinks is `swrm memory sync`: every installed CLI's memory dirs,
// profile homes included as Sync covers them, linked to the store, then
// MEMORY.md reconciled (prune removes dead links). The CLIs are asked for
// their versions before the lock is taken, under Sync's deadline, and one
// target's error does not stop the rest.
func (l Layout) SyncMemoryLinks(ctx context.Context, opts SyncOptions, prune bool) (MemoryReport, error) {
	var rep MemoryReport
	dctx, cancel := context.WithTimeout(ctx, detectTimeout)
	detected := installedFromOptions(dctx, opts)
	cancel()
	run := func() error {
		var notes SyncReport
		installed, _ := withProfileHomes(detected, opts, &notes)
		rep.Notes = notes.Notes
		for _, in := range installed {
			acts, errs := l.linkMemory(targetLabel(in.Adapter), in.Adapter.ConfigTargets(), opts.DryRun, opts.Reconcile)
			rep.Actions = append(rep.Actions, acts...)
			rep.Errs = append(rep.Errs, errs...)
		}
		var kept []string
		var err error
		rep.Indexed, rep.Pruned, kept, err = l.reconcileIndex(opts.DryRun, prune)
		if errors.Is(err, ErrFileChanged) {
			rep.Indexed, rep.Pruned = nil, nil
			rep.Notes = append(rep.Notes, err.Error())
		} else if err != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("memory index reconcile: %w", err))
		}
		if len(kept) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf("MEMORY.md: dead link(s) to %s share a line with a live one — edit that line by hand", strings.Join(kept, ", ")))
		}
		return nil
	}
	if opts.DryRun {
		return rep, run()
	}
	return rep, l.Locked(ctx, run)
}

// linkMemory links one target's memory dirs to the store; the engine and
// SyncMemoryLinks share it.
func (l Layout) linkMemory(label string, t adapter.ConfigTargets, dryRun, reconcile bool) ([]MemoryAction, []error) {
	var acts []MemoryAction
	var errs []error
	for _, dir := range append([]string{t.MemoryDir}, t.LegacyMemoryDirs...) {
		if dir == "" {
			continue
		}
		act, err := l.SyncMemory(label, dir, dryRun, reconcile)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s memory %s: %w", label, dir, err))
			continue
		}
		acts = append(acts, act)
	}
	return acts, errs
}

// SyncMemory ensures targetDir in a CLI points to the canonical personal memory
// directory. Without active memory it touches nothing: linking a CLI to a
// missing store leaves dangling links, or a loop when the store itself is a
// link to that CLI's directory.
func (l Layout) SyncMemory(cliID, targetDir string, dryRun bool, reconcile ...bool) (MemoryAction, error) {
	if targetDir == "" {
		return MemoryAction{CLI: cliID, Action: "kept"}, nil
	}
	doReconcile := len(reconcile) > 0 && reconcile[0]
	canonical, ok := l.activeMemoryDir()
	if !ok {
		return MemoryAction{CLI: cliID, Target: targetDir, Action: "kept", Detail: "no personal memory"}, nil
	}

	if SameFile(canonical, targetDir) {
		return MemoryAction{CLI: cliID, Target: targetDir, Action: "kept", Detail: "canonical store directory"}, nil
	}

	link := func() error {
		if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
			return err
		}
		return os.Symlink(canonical, targetDir)
	}

	st, err := os.Lstat(targetDir)
	if os.IsNotExist(err) {
		if !dryRun {
			if err := link(); err != nil {
				return MemoryAction{}, err
			}
		}
		return MemoryAction{CLI: cliID, Target: targetDir, Action: "linked"}, nil
	}
	if err != nil {
		return MemoryAction{}, err
	}

	if st.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(targetDir)
		if err != nil {
			return MemoryAction{}, err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(targetDir), target)
		}
		if filepath.Clean(target) == filepath.Clean(canonical) || SameFile(target, canonical) {
			return MemoryAction{CLI: cliID, Target: targetDir, Action: "kept"}, nil
		}
		// A live link elsewhere is the user's own wiring; only a dangling one
		// is ours to repair unasked.
		_, statErr := os.Stat(targetDir)
		dangling := statErr != nil
		if !dangling && !doReconcile {
			return MemoryAction{
				CLI:    cliID,
				Target: targetDir,
				Action: "skipped-foreign",
				Detail: fmt.Sprintf("symlink points to %s (use --reconcile)", target),
			}, nil
		}
		if !dryRun {
			if err := os.Remove(targetDir); err != nil {
				return MemoryAction{}, err
			}
			if err := link(); err != nil {
				return MemoryAction{}, err
			}
		}
		detail := "updated symlink target"
		if dangling {
			detail = "replaced dangling symlink"
		}
		return MemoryAction{CLI: cliID, Target: targetDir, Action: "relinked", Detail: detail}, nil
	}

	kind := "file"
	if st.IsDir() {
		kind = "directory"
	}
	if !doReconcile {
		return MemoryAction{
			CLI:    cliID,
			Target: targetDir,
			Action: "skipped-foreign",
			Detail: kind + " exists and is not a symlink (use --reconcile)",
		}, nil
	}
	if !dryRun {
		if _, err := backup(l.BackupsDir(), targetDir); err != nil {
			return MemoryAction{}, err
		}
		if err := os.RemoveAll(targetDir); err != nil {
			return MemoryAction{}, err
		}
		if err := link(); err != nil {
			return MemoryAction{}, err
		}
	}
	return MemoryAction{CLI: cliID, Target: targetDir, Action: "reconciled", Detail: kind + " backed up and replaced with symlink"}, nil
}

// OwnsMemoryLink reports whether path is a symlink pointing to the store's memory directory.
func (l Layout) OwnsMemoryLink(path string) (bool, string) {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return false, ""
	}
	target, err := os.Readlink(path)
	if err != nil {
		return false, ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	canonical := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}
	if filepath.Clean(target) == filepath.Clean(canonical) || SameFile(target, canonical) {
		return true, target
	}
	return false, target
}

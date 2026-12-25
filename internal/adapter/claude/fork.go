// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"io/fs"
	"path/filepath"

	"github.com/maxpill/swrm/internal/adapter"
)

// Fork is unsupported. See Capabilities for why: the file work is
// straightforward, but nothing here has verified that `claude -r` will open a
// transcript swrm wrote, and a fork that Claude rejects — or half-reads — costs
// a conversation rather than a keystroke.
func (a *Adapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}

// Delete is unsupported because trashing the transcript already is one: a
// Claude session is a single file with no index beside it.
func (a *Adapter) Delete(context.Context, adapter.Session) error {
	return adapter.ErrNotSupported
}

// SessionFiles is the transcript plus everything under <transcript dir>/<id>/
// (subagents/, tool-results/) and the home's file-history/<id>/ and
// session-env/<id>/.
func (a *Adapter) SessionFiles(s adapter.Session) []string {
	if s.SourcePath == "" {
		return nil
	}
	files := []string{s.SourcePath}
	roots := []string{filepath.Join(filepath.Dir(s.SourcePath), s.ID)}
	if proj := filepath.Dir(s.SourcePath); filepath.Base(filepath.Dir(proj)) == "projects" {
		home := filepath.Dir(filepath.Dir(proj))
		roots = append(roots, filepath.Join(home, "file-history", s.ID), filepath.Join(home, "session-env", s.ID))
	}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				files = append(files, p)
			}
			return nil
		})
	}
	return files
}

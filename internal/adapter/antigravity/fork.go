// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/maxpill/swrm/internal/adapter"
)

// Fork is unsupported, and this is a conclusion rather than a deferral.
//
// Mechanically it looks trivial: copy <uuid>.db and delete the steps past the
// cut. It is not. trajectory_meta.trajectory_id and cascade_id carry the
// conversation's identity, and trajectory_metadata_blob.data and
// parent_references.data are protobuf swrm does not own. convdb.go already
// states that the step-type table was inferred from real conversations and that
// an unrecognised type is skipped rather than guessed at — guessing in the write
// direction corrupts a conversation instead of dropping a line from a view.
//
// agy also holds these files open with WAL, and every read path here goes to
// lengths not to disturb that (immutable=1, query_only). Writing beside them
// contradicts the whole file.
func (a *Adapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}

// Delete is unsupported: no agy subcommand for it is verified on the installed build.
func (a *Adapter) Delete(context.Context, adapter.Session) error {
	return adapter.ErrNotSupported
}

// SessionFiles is the conversation database plus SQLite's sidecars, and the
// brain/<id>/ tree and annotations/<id>.pbtxt agy keeps beside it. The -wal
// file can hold committed data that has not been checkpointed into the main
// database, so leaving it behind leaves part of the conversation behind.
func (a *Adapter) SessionFiles(s adapter.Session) []string {
	if s.SourcePath == "" {
		return nil
	}
	files := []string{s.SourcePath}
	root := filepath.Dir(filepath.Dir(s.SourcePath))
	for _, p := range []string{s.SourcePath + "-wal", s.SourcePath + "-shm", filepath.Join(root, "annotations", s.ID+".pbtxt")} {
		if _, err := os.Stat(p); err == nil {
			files = append(files, p)
		}
	}
	if s.ID != "" {
		_ = filepath.WalkDir(filepath.Join(root, "brain", s.ID), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				files = append(files, p)
			}
			return nil
		})
	}
	return files
}

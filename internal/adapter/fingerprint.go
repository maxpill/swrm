// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"os"
	"strconv"
)

// FileFingerprint is mtime-unix-nanos + size — cheap change detection for
// cache invalidation without hashing content.
func FileFingerprint(st os.FileInfo) string {
	return strconv.FormatInt(st.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(st.Size(), 10)
}

// DBFingerprint is FileFingerprint for a SQLite database in WAL mode. Commits
// land in <db>-wal and leave the main file's mtime and size alone until a
// checkpoint, so the main file alone would call a changed database unchanged.
// With no -wal file the result is exactly FileFingerprint.
func DBFingerprint(path string, st os.FileInfo) string {
	fp := FileFingerprint(st)
	if wal, err := os.Stat(path + "-wal"); err == nil {
		fp += "+wal:" + FileFingerprint(wal)
	}
	return fp
}

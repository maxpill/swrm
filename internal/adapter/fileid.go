// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"os"
	"syscall"
)

// FileID is the device and inode behind st: a file replaced by rename keeps
// its path and loses its inode.
func FileID(st os.FileInfo) (dev, ino uint64) {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return uint64(s.Dev), s.Ino //nolint:unconvert // Dev is int32 on darwin
	}
	return 0, 0
}

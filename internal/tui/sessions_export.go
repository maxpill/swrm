// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/maxpill/swrm/internal/config"
)

// writeExport refuses to replace an existing file unless overwrite is set.
func writeExport(path, body string, overwrite bool) error {
	if overwrite {
		return config.WriteFileAtomic(path, []byte(body), 0o600)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s already exists — not overwritten", filepath.Base(path))
		}
		return err
	}
	if _, err := f.WriteString(body); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

type exportDoneMsg struct {
	path string
	err  error
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/maxpill/swrm/internal/config"
)

// FindBinary resolves a vendor CLI on PATH, else in ~/.local/bin, where the
// vendor installers put it; ok is false when neither holds it.
func FindBinary(name string) (path string, ok bool) {
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	home, _ := config.UserHome()
	p := filepath.Join(home, ".local", "bin", name)
	if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
		return p, true
	}
	return name, false
}

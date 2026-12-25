// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/export"
)

// Retention is how long a handoff file stays before the next write prunes it.
const Retention = 30 * 24 * time.Hour

// Dir is where handoff files live, private to the user.
func Dir() string { return filepath.Join(config.Home(), "handoff") }

// Write stores doc under a unique name and returns its path. The directory and
// file are private: a handoff holds whatever the conversation did.
func Write(sess adapter.Session, doc string, now time.Time) (string, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	base := sess.CLI + "-" + export.ShortID(sess) + "-" + now.Format("20060102-150405")
	var path string
	var f *os.File
	for n := 0; ; n++ {
		path = filepath.Join(dir, base+".md")
		if n > 0 {
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.md", base, n))
		}
		var err error
		if f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
			break
		} else if !os.IsExist(err) {
			return "", err
		}
	}
	_, err := f.WriteString(doc)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", err
	}
	prune(dir, path, now)
	return path, nil
}

func prune(dir, keep string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() || p == keep || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > Retention {
			_ = os.Remove(p)
		}
	}
}

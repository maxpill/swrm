// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// collectSessionFiles lists projects/<dir>/<id>.jsonl. Sub-agent transcripts
// under <id>/subagents/ are deliberately excluded: they share the parent's
// session id, `claude -r` cannot open them, and they are part of the parent
// conversation rather than history of their own. A project dir that cannot
// be read is returned in unreadable rather than failing every other project:
// the caller must keep its known sessions, or the merge would erase them.
func collectSessionFiles(home string) (files []string, unreadable []error, err error) {
	root := filepath.Join(home, "projects")
	projects, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, p.Name()))
		if err != nil {
			unreadable = append(unreadable, &unreadableDir{dir: filepath.Join(root, p.Name()), err: err})
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".jsonl" {
				files = append(files, filepath.Join(root, p.Name(), e.Name()))
			}
		}
	}
	sort.Strings(files)
	return files, unreadable, nil
}

type unreadableDir struct {
	dir string
	err error
}

func (e *unreadableDir) Error() string { return e.err.Error() }
func (e *unreadableDir) Unwrap() error { return e.err }

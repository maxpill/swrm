// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"bufio"
	"os"
	"slices"
	"sort"
)

// ShapeDrift lists the keys ours writes that the vendor's own file no longer
// carries, per record kind both files hold. A key the vendor added is not
// drift: an older writer's records are still readable. A key it dropped or
// renamed is, because ours would then hold a field the CLI no longer reads in
// place of the one it does.
func ShapeDrift(ours, vendor Shape) []string {
	var drift []string
	for kind, keys := range ours {
		theirs, ok := vendor[kind]
		if !ok {
			continue
		}
		for _, k := range keys {
			if !slices.Contains(theirs, k) {
				drift = append(drift, kind+"."+k)
			}
		}
	}
	sort.Strings(drift)
	return drift
}

// ShapeFromSets turns per-kind key sets into a Shape with sorted keys.
func ShapeFromSets(sets map[string]map[string]bool) Shape {
	out := Shape{}
	for kind, keys := range sets {
		for k := range keys {
			out[kind] = append(out[kind], k)
		}
		sort.Strings(out[kind])
	}
	return out
}

// NewestFile is the most recently modified of files that keep accepts, newest
// first so keep (which may read the file) runs as few times as possible.
func NewestFile(files []string, keep func(string) bool) (string, bool) {
	type entry struct {
		path string
		mod  int64
	}
	var es []entry
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			es = append(es, entry{f, st.ModTime().UnixNano()})
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].mod > es[j].mod })
	for _, e := range es {
		if keep(e.path) {
			return e.path, true
		}
	}
	return "", false
}

// FirstLine is a file's first line, however long.
func FirstLine(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if len(line) > 0 {
		return line, nil
	}
	return nil, err
}

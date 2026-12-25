// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dryThenReal syncs twice, asserting the dry run named every line of the real
// one and wrote nothing, and that a third pass has nothing left to do.
func (f *itemsFixture) dryThenReal() SyncReport {
	f.t.Helper()
	before := snapshot(f.t, f.root, f.l.Root)
	dry := f.sync(SyncOptions{DryRun: true})
	if after := snapshot(f.t, f.root, f.l.Root); !equalTrees(before, after) {
		f.t.Errorf("dry run wrote:\n%s", diffTrees(before, after))
	}
	rep := f.sync(SyncOptions{})
	if got, want := normDry(stripped(dry.Lines)), normDry(stripped(rep.Lines)); got != want {
		f.t.Errorf("dry run reported\n%s\nreal run did\n%s", got, want)
	}
	if again := f.sync(SyncOptions{}); again.Changed() {
		f.t.Errorf("second sync changed:\n%s", strings.Join(again.Lines, "\n"))
	}
	return rep
}

func stripped(lines []string) []string {
	out := slices.Clone(lines)
	for i, l := range out {
		out[i], _, _ = strings.Cut(l, " (backup ")
	}
	slices.Sort(out)
	return out
}

func rename(t *testing.T, from, to, old, repl string) {
	t.Helper()
	data := read(t, from)
	if !strings.Contains(data, old) {
		t.Fatalf("%s has no %q:\n%s", from, old, data)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	writeFile(t, to, strings.Replace(data, old, repl, 1))
}

const readerAgent = "---\nname: reader\ndescription: Reads\ntools: Read, Grep\n---\nRead it.\n"

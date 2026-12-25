// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Writes go to a temp file that is renamed over the bundle, so a crash cannot leave a half-written file.
// Another hard link to the old file keeps the old content.
func TestWriteBundleFileReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	path, other := filepath.Join(dir, "b.json"), filepath.Join(dir, "old.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, other); err != nil {
		t.Fatal(err)
	}
	if err := writeBundleFile(path, []byte("new"), false); err == nil {
		t.Fatal("an existing file was overwritten without -f")
	}
	if err := writeBundleFile(path, []byte("new"), true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Errorf("bundle = %q", got)
	}
	if got, _ := os.ReadFile(other); string(got) != "old" {
		t.Errorf("the old file was rewritten in place: %q", got)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}
	fresh := filepath.Join(dir, "fresh.json")
	if err := writeBundleFile(fresh, []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(fresh); st.Mode().Perm() != 0o600 {
		t.Errorf("new file mode = %v, want 0600", st.Mode().Perm())
	}
}

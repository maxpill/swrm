// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFailedItemDoesNotLoseTheOthersBaseline(t *testing.T) {
	f := twoCommands(t)
	zz := filepath.Join(f.oc, "commands", "zz.md")
	if err := os.MkdirAll(zz, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.l.CommandPath("zz"), "Zz\n")
	writeFile(t, f.l.CommandPath("fresh"), "Fresh\n")
	for _, v := range []string{"v2", "v3", "v4"} {
		writeFile(t, f.l.CommandPath("mine"), "Do mine "+v+"\n")
		writeFile(t, f.l.CommandPath("other"), "Other "+v+"\n")
		rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
		if err != nil || len(rep.Errs) == 0 {
			t.Fatalf("want the blocked write to fail: %v", err)
		}
		if hasNote(rep, "edited by hand") {
			t.Fatalf("%s: swrm's own file read as a hand edit:\n%s", v, strings.Join(rep.Notes, "\n"))
		}
		for _, n := range []string{"mine", "other"} {
			if got := read(t, filepath.Join(f.oc, "commands", n+".md")); !strings.Contains(got, v) {
				t.Fatalf("%s stuck at %q, want %s", n, got, v)
			}
		}
	}
	if err := os.Remove(zz); err != nil {
		t.Fatal(err)
	}
	if _, err := f.l.RemoveCommand("fresh"); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	if exists(filepath.Join(f.oc, "commands", "fresh.md")) {
		t.Error("a file written by a partly failed sync was never removed")
	}
}

// A sync killed after writing a file but before saving the lock.
func TestKilledSyncDoesNotMakeItsOwnFileAHandEdit(t *testing.T) {
	f := twoCommands(t)
	writeFile(t, f.l.CommandPath("mine"), "Do mine v2\n")
	oc := filepath.Join(f.oc, "commands", "mine.md")
	afterItemWrite = func(path string) {
		if path == oc {
			panic("killed")
		}
	}
	t.Cleanup(func() { afterItemWrite = nil })
	func() {
		defer func() { _ = recover() }()
		f.sync(SyncOptions{})
		t.Fatal("not killed")
	}()
	afterItemWrite = nil
	if !strings.Contains(read(t, oc), "v2") {
		t.Fatal("setup: v2 was not written")
	}
	writeFile(t, f.l.CommandPath("mine"), "Do mine v3\n")
	rep := f.dryThenReal()
	if hasNote(rep, "edited by hand") || !strings.Contains(read(t, oc), "v3") {
		t.Errorf("stuck at %q:\n%s", read(t, oc), strings.Join(rep.Notes, "\n"))
	}
}

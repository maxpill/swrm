// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenInEditorSplitsArgs(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "ed.sh")
	out := filepath.Join(dir, "out")
	body := "#!/bin/sh\necho \"$@\" > " + out + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", script+" -w --flag")
	if opened, err := openInEditor("/some/file"); err != nil || !opened {
		t.Fatal(opened, err)
	}
	got, _ := os.ReadFile(out)
	if string(got) != "-w --flag /some/file\n" {
		t.Errorf("editor argv = %q", got)
	}
}

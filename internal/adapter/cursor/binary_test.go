// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package cursor

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func isolate(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", t.TempDir())
	return binDir
}

func installFake(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "cursor-agent")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho 1.2.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDetectMissing(t *testing.T) {
	isolate(t)
	d, err := New().Detect(context.Background())
	if err != nil || d.Installed {
		t.Errorf("Detect = %+v, %v; want not installed", d, err)
	}
}

func TestMissingBinaryErrors(t *testing.T) {
	isolate(t)
	a := New()
	if _, err := a.LaunchCommand("/w", nil); err == nil || err.Error() != errNotInstalled.Error() {
		t.Errorf("LaunchCommand err = %v", err)
	}
	if _, err := a.ResumeCommand(adapter.Session{ID: "c1"}); err == nil {
		t.Error("ResumeCommand: want error")
	}
	if _, err := a.ResumeLatestCommand("/w"); err == nil {
		t.Error("ResumeLatestCommand: want error")
	}
}

func TestCommandShapes(t *testing.T) {
	bin := installFake(t, isolate(t))
	a := New()
	s, err := a.ResumeCommand(adapter.Session{ID: "c1", Cwd: "/w"})
	if err != nil || s.Cmd != bin || !reflect.DeepEqual(s.Args, []string{"--resume", "c1"}) || s.Dir != "/w" {
		t.Errorf("ResumeCommand = %+v, %v", s, err)
	}
	s, err = a.ResumeLatestCommand("/w")
	if err != nil || !reflect.DeepEqual(s.Args, []string{"resume"}) {
		t.Errorf("ResumeLatestCommand = %+v, %v", s, err)
	}
	s, err = a.LaunchCommand("/w", []string{"-x"})
	if err != nil || s.Cmd != bin || !reflect.DeepEqual(s.Args, []string{"-x"}) {
		t.Errorf("LaunchCommand = %+v, %v", s, err)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package wizard

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// loginStub is detected at a path its name on PATH does not lead to.
type loginStub struct {
	adapter.Adapter
	bin string
}

func (s loginStub) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "stub", Binary: "swrm-no-such-binary"}
}
func (s loginStub) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{LoginArgs: []string{"auth", "login"}}
}
func (s loginStub) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true, BinaryPath: s.bin, Version: "1"}, nil
}

// The login must run the detected binary path, not the bare name looked up on PATH.
func TestStepAuthRunsTheDetectedBinaryAndReportsAFailure(t *testing.T) {
	l, _ := newHome(t)
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	for _, tc := range []struct{ exit, want string }{{"0", ""}, {"3", "stub login failed: exit status 3"}} {
		bin := filepath.Join(dir, "cli-"+tc.exit)
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" > '"+log+"'\nexit "+tc.exit+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		adapter.Reset([]adapter.Adapter{loginStub{bin: bin}})
		answer(t, "y")
		out := captureStderr(t, func() {
			if err := stepAuth(context.Background(), l); err != nil {
				t.Error(err)
			}
		})
		if args, err := os.ReadFile(log); err != nil || strings.TrimSpace(string(args)) != "auth login" {
			t.Errorf("exit %s: the login ran with %q (%v)", tc.exit, args, err)
		}
		if tc.want == "" && out != "" || !strings.Contains(out, tc.want) {
			t.Errorf("exit %s: stderr %q, want %q", tc.exit, out, tc.want)
		}
		_ = os.Remove(log)
	}
}

func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()
	f()
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

type signedInStub struct{ loginStub }

func (signedInStub) AuthStatus(context.Context, []string) (adapter.Auth, error) {
	return adapter.Auth{SignedIn: true, Account: "dev@example.com"}, nil
}

func TestStepAuthSkipsASignedInCLI(t *testing.T) {
	l, _ := newHome(t)
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	ran := filepath.Join(t.TempDir(), "ran")
	bin := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > '"+ran+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	adapter.Reset([]adapter.Adapter{signedInStub{loginStub{bin: bin}}})
	answer(t, "y")
	if err := stepAuth(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("a signed-in CLI was asked to log in again: %v", err)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The copy tool follows the session: Wayland, then X, pbcopy on macOS, and
// none at all over SSH, where the terminal is asked instead.
func TestClipboardToolsFollowTheSession(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	x := [][]string{{"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}
	for _, tc := range []struct {
		goos string
		env  map[string]string
		want [][]string
	}{
		{"darwin", map[string]string{"DISPLAY": ":0"}, [][]string{{"pbcopy"}}},
		{"linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}, append([][]string{{"wl-copy"}}, x...)},
		{"linux", map[string]string{"DISPLAY": ":0"}, x},
		{"linux", nil, nil},
	} {
		got := clipboardTools(tc.goos, env(tc.env))
		if !slices.EqualFunc(got, tc.want, slices.Equal) {
			t.Errorf("clipboardTools(%s, %v) = %q, want %q", tc.goos, tc.env, got, tc.want)
		}
	}
}

// A failing tool gives way to the next one, so one failure does not leave the session with no copy.
func TestCopyTriesTheNextToolAfterAFailure(t *testing.T) {
	bin := t.TempDir()
	out := filepath.Join(t.TempDir(), "clip")
	for name, body := range map[string]string{
		"wl-copy": "#!/bin/sh\nexit 1\n",
		"xclip":   "#!/bin/sh\n/bin/cat > '" + out + "'\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	msg, ok := copyWith([][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}}, "hello", "message 1")().(copiedMsg)
	if !ok || msg.err != nil || msg.osc52 != "" {
		t.Fatalf("copy = %#v", msg)
	}
	if got, _ := os.ReadFile(out); string(got) != "hello" {
		t.Errorf("xclip got %q", got)
	}
}

// With no tool that works the terminal is asked through OSC 52, written as
// part of a frame rather than raw to stdout under bubbletea's renderer.
func TestCopyFallsBackToTheTerminal(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	msg, ok := copyWith([][]string{{"pbcopy"}}, "hello", "message 1")().(copiedMsg)
	if !ok || msg.err != nil || msg.osc52 != "hello" {
		t.Fatalf("copy = %#v, want the terminal asked", msg)
	}
	r := newTestRoot(t)
	_, cmd := r.Update(msg)
	seq := ansi.SetSystemClipboard("hello")
	lines := strings.Split(r.View(), "\n")
	if !strings.HasPrefix(lines[len(lines)-1], seq) {
		t.Fatal("the frame does not carry the OSC 52 sequence on its last line")
	}
	r.Update(drain(cmd))
	if strings.Contains(r.View(), seq) {
		t.Error("the sequence is sent on every frame")
	}
}

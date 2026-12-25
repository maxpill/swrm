// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
)

func TestEnterInTheExportPickerSavesAndRightOpensAFolder(t *testing.T) {
	r, s := exportReadyRoot(t)
	s.workDir = t.TempDir()
	if err := os.Mkdir(filepath.Join(s.workDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Update(press(t, r, "e"))
	press(t, r, "down")
	if row := s.exportPicker.rows[s.exportPicker.idx]; row.name != "sub/" {
		t.Fatalf("the cursor is on %q, want the folder", row.name)
	}
	press(t, r, "right")
	if want := filepath.Join(s.workDir, "sub"); s.exportPicker.cwd != want {
		t.Fatalf("→ went to %q, want %q", s.exportPicker.cwd, want)
	}
	r.Update(pickerLoadCmd(s.exportPicker.cwd)())
	if row := s.exportPicker.rows[s.exportPicker.idx]; row.name != "../" {
		t.Fatalf("the cursor is on %q, want the parent row", row.name)
	}
	done, ok := press(t, r, "enter").(exportDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("enter on a folder row = %#v, want the export", done)
	}
	if dir := filepath.Dir(done.path); dir != filepath.Join(s.workDir, "sub") {
		t.Errorf("exported into %q", dir)
	}
}

func TestReaderEOpensTheDestinationPicker(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(keyMsg("e"))
	if s.exportPicker == nil {
		t.Fatal("e in the reader did not open the destination picker")
	}
	if out := ansi.Strip(s.View(Frame{Width: wideWidth, Height: 30, T: NewTheme()})); !strings.Contains(out, "export to") {
		t.Errorf("the picker is hidden behind the reader:\n%s", out)
	}
	s.Update(keyMsg("esc"))
	if s.exportPicker != nil || s.reader == nil {
		t.Errorf("esc: picker %v, reader %v", s.exportPicker != nil, s.reader != nil)
	}
}

func TestAClickDoesNotReachTheListUnderThePicker(t *testing.T) {
	registerFakeAdapter()
	s := newTestSessions(t)
	s.width, s.height = wideWidth, testHeight
	s.cursor = firstSessionRow(s)
	s.filtering = true
	s.click(wideWidth-5, 4)
	s.Update(keyMsg("e"))
	if s.reader == nil || s.exportPicker == nil {
		t.Fatal("setup: no picker over the reader")
	}
	reader, cursor := s.reader, s.cursor
	for y := range 12 {
		if s.click(5, y); s.reader != reader || s.cursor != cursor {
			t.Fatalf("a click on line %d went through the destination picker to the list", y)
		}
	}
}

func TestExportPickerUsesStartupWorkingDir(t *testing.T) {
	s := newTestSessions(t)
	s.workDir = t.TempDir()
	t.Chdir(t.TempDir())
	s.startExportPicker(adapter.Session{CLI: "claude", ID: "x"}, 0)
	if s.exportPicker.startCwd != s.workDir {
		t.Errorf("picker cwd = %q, want startup dir %q", s.exportPicker.startCwd, s.workDir)
	}
}

func TestExportPickerFocusesInputInTypingModes(t *testing.T) {
	s := newTestSessions(t)
	s.startExportPicker(adapter.Session{CLI: "claude", ID: "x", Title: "t"}, 0)
	s.updateExportPicker(keyMsg("/"))
	if !s.exportPicker.input.Focused() {
		t.Fatal("path input not focused")
	}
	s.updateExportPicker(tea.KeyMsg{Type: tea.KeyEscape})
	if s.exportPicker.input.Focused() {
		t.Fatal("input still focused after esc")
	}
	s.updateExportPicker(keyMsg("f"))
	if !s.exportPicker.input.Focused() {
		t.Fatal("filename input not focused")
	}
}

// A deep destination is a long path, and the input keeps all of it.
func TestExportPathInputKeepsALongPath(t *testing.T) {
	s := newTestSessions(t)
	s.workDir = "/" + strings.Repeat("deep/", 80)
	s.startExportPicker(adapter.Session{CLI: "claude", ID: "x", Title: "t"}, 0)
	s.updateExportPicker(keyMsg("/"))
	if got, want := s.exportPicker.input.Value(), filepath.Clean(s.workDir); got != want {
		t.Errorf("path input holds %d runes, want %d", len(got), len(want))
	}
}

func TestExportFooterFollowsItsMode(t *testing.T) {
	s := newTestSessions(t)
	s.startExportPicker(adapter.Session{CLI: "claude", ID: "x", Title: "t"}, 0)
	s.updateExportPicker(keyMsg("f"))
	if got := helps(s.Keys()); strings.Contains(got, "shortcuts") || strings.Contains(got, "into/parent") {
		t.Errorf("typing a filename, the footer says %q", got)
	}
	if got := ansi.Strip(s.viewExportPicker(frameOf(wideWidth))); strings.Contains(got, "into/parent") {
		t.Errorf("typing a filename, the picker's hint says navigation keys:\n%s", got)
	}
}

// An overwritten export stays private and is replaced atomically, so a kill never leaves it truncated.
func TestExportOverwriteIsPrivateAndAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.md")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeExport(path, "new", false); err == nil {
		t.Fatal("an existing export was replaced without confirmation")
	}
	if err := writeExport(path, "new", true); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" || st.Mode().Perm() != 0o600 {
		t.Errorf("export = %q, mode %v; want the new text at 0600", got, st.Mode().Perm())
	}
}

// exportReadyRoot returns a root whose sessions screen has one selected row.
func exportReadyRoot(t *testing.T) (*root, *sessionsScreen) {
	t.Helper()
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.cache.Sessions = []adapter.Session{{CLI: "fakeresume", ID: "zzz", Title: "fix pricing", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	return r, s
}

func TestExportPickerLoadsItsDirectoryOnOpen(t *testing.T) {
	r, s := exportReadyRoot(t)
	msg := press(t, r, "e")
	got, ok := msg.(exportPickerDirMsg)
	if !ok {
		t.Fatalf("e produced %#v, want the directory load", msg)
	}
	if got.dir != s.exportPicker.cwd || len(got.rows) == 0 {
		t.Errorf("loaded %q with %d rows, picker is at %q", got.dir, len(got.rows), s.exportPicker.cwd)
	}
}

func TestExportPickerIgnoresAStaleDirectory(t *testing.T) {
	r, s := exportReadyRoot(t)
	press(t, r, "e")
	s.exportPicker.rows = []exportPickerRow{{name: "keep.md"}}
	r.Update(exportPickerDirMsg{dir: "/somewhere/else", rows: nil})
	if len(s.exportPicker.rows) != 1 {
		t.Error("a listing for another directory replaced the current one")
	}
}

func TestExportPickerPathEnterReturnsToNavigation(t *testing.T) {
	r, s := exportReadyRoot(t)
	press(t, r, "e")
	press(t, r, "/")
	s.exportPicker.input.SetValue(t.TempDir())
	press(t, r, "enter")
	if s.exportPicker.mode != pickerNav {
		t.Error("path enter left the picker in path mode")
	}
}

func TestExportPickerAsksBeforeOverwriting(t *testing.T) {
	r, s := exportReadyRoot(t)
	press(t, r, "e")
	dir := t.TempDir()
	target := filepath.Join(dir, "out.md")
	if err := os.WriteFile(target, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.exportPicker.cwd, s.exportPicker.filename = dir, "out.md"
	s.exportPicker.rows = []exportPickerRow{{name: "out.md"}}
	s.exportPicker.idx = 0

	if msg := press(t, r, "enter"); msg != nil {
		t.Fatalf("first enter wrote: %#v", msg)
	}
	if s.exportPicker == nil || !strings.Contains(s.exportPicker.err, "exists") {
		t.Fatalf("no overwrite prompt, picker = %+v", s.exportPicker)
	}
	if b, _ := os.ReadFile(target); string(b) != "precious" {
		t.Fatalf("file clobbered: %q", b)
	}
	done, ok := press(t, r, "enter").(exportDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("confirmed enter = %#v", done)
	}
	if b, _ := os.ReadFile(target); string(b) == "precious" {
		t.Error("confirmed overwrite did not write")
	}
}

func TestExportNeverOverwritesSilently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.md")
	if err := writeExport(path, "one", false); err != nil {
		t.Fatal(err)
	}
	if err := writeExport(path, "two", false); err == nil {
		t.Error("second write over an existing file succeeded")
	}
	if b, _ := os.ReadFile(path); string(b) != "one" {
		t.Errorf("file = %q, want one", b)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("a transcript export must be private: %v %v", st.Mode(), err)
	}
}

func TestExportPickerRowsFitTheFrame(t *testing.T) {
	_, s := exportReadyRoot(t)
	s.exportPicker = &exportPickerState{cwd: "/x", filename: "a.md", help: nil}
	for i := 0; i < 100; i++ {
		s.exportPicker.rows = append(s.exportPicker.rows, exportPickerRow{name: "f"})
	}
	s.exportPicker.idx = 90
	f := Frame{Width: 100, Height: 20, T: NewTheme()}
	if n := strings.Count(s.viewExportPicker(f), "\n") + 1; n > f.Height {
		t.Errorf("picker is %d lines in a %d-line frame", n, f.Height)
	}
}

func TestReaderExportShowsItsStatus(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(exportDoneMsg{err: os.ErrExist})
	if !strings.Contains(s.Status(), "export failed") {
		t.Errorf("reader status hides the export result: %q", s.Status())
	}
}

func TestExportPickerClipsAndStripsRows(t *testing.T) {
	s := newSessionsScreen(NewTheme())
	s.exportPicker = &exportPickerState{
		cwd:  "/tmp/" + strings.Repeat("d", 200) + hostile,
		rows: []exportPickerRow{{name: strings.Repeat("n", 200) + hostile}},
	}
	out := s.viewExportPicker(frameOf(80))
	if strings.Contains(out, "\x1b]52") || strings.Contains(out, "\x1b[2J") {
		t.Errorf("export picker leaks controls: %q", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if ansi.StringWidth(l) > 80 {
			t.Errorf("line wider than the terminal: %d", ansi.StringWidth(l))
		}
	}
}

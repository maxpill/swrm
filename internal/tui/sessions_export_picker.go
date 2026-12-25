// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/export"
)

// exportPickerState is the sub-modal under `e`: where to drop the
// rendered session markdown. A tree of one directory at a time,
// shortcuts to ~/Desktop, ~/Downloads, ~ and the working dir at open
// time, a filename input (defaulted from export.Filename), and an
// optional path input for power users. Saving auto-creates the
// destination directory so the user never hits a "no such file".
type exportPickerState struct {
	sess     adapter.Session
	cost     float64
	startCwd string // working dir at TUI startup; the "." shortcut
	cwd      string // directory the tree currently shows
	rows     []exportPickerRow
	idx      int
	filename string
	mode     exportPickerMode
	err      string
	// overwrite is set once the user has seen "exists" and pressed enter again.
	overwrite bool
	help      []pickerShortcut
	input     textinput.Model
}

type exportPickerRow struct {
	name  string // display label; trailing "/" marks directories
	isDir bool
}

type exportPickerMode int

const (
	pickerNav exportPickerMode = iota
	pickerPath
	pickerFilename
)

type pickerShortcut struct {
	key   string
	label string
	path  string
}

func (s *sessionsScreen) startExportPicker(sess adapter.Session, cost float64) tea.Cmd {
	home, _ := config.UserHome()
	if home == "" {
		home = os.TempDir()
	}
	cwd := s.workDir
	if cwd == "" {
		cwd = home
	}
	in := textinput.New()
	in.CharLimit = 0 // a deep destination outruns any limit, and SetValue would cut it
	p := &exportPickerState{
		sess:     sess,
		cost:     cost,
		startCwd: cwd,
		filename: export.Filename(sess),
		mode:     pickerNav,
		input:    in,
		help: []pickerShortcut{
			{"1", "Desktop", filepath.Join(home, "Desktop")},
			{"2", "Downloads", filepath.Join(home, "Downloads")},
			{"3", "Home", home},
			{"4", ".", cwd},
		},
	}
	p.setWidth(s.width)
	s.exportPicker = p
	return s.runPickerLoad(cwd)
}

// setWidth fits the input to the terminal, less its prompt and the cursor.
func (p *exportPickerState) setWidth(width int) { setInputWidth(&p.input, width-3) }

type exportPickerDirMsg struct {
	dir  string
	rows []exportPickerRow
	err  error
}

// pickerLoadCmd is run from Update via tea.Cmd, so the directory read
// stays off Update's synchronous path.
func pickerLoadCmd(dir string) tea.Cmd {
	dir = filepath.Clean(dir)
	return func() tea.Msg {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return exportPickerDirMsg{dir: dir, err: err}
		}
		var dirs, files []exportPickerRow
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if e.IsDir() {
				dirs = append(dirs, exportPickerRow{name: name + "/", isDir: true})
			} else {
				files = append(files, exportPickerRow{name: name})
			}
		}
		less := func(a, b string) bool { return strings.ToLower(a) < strings.ToLower(b) }
		sort.Slice(dirs, func(i, j int) bool { return less(dirs[i].name, dirs[j].name) })
		sort.Slice(files, func(i, j int) bool { return less(files[i].name, files[j].name) })
		rows := []exportPickerRow{}
		if parent := filepath.Dir(dir); parent != dir {
			rows = append(rows, exportPickerRow{name: "../", isDir: true})
		}
		rows = append(rows, dirs...)
		rows = append(rows, files...)
		return exportPickerDirMsg{dir: dir, rows: rows}
	}
}

func (s *sessionsScreen) runPickerLoad(dir string) tea.Cmd {
	dir = filepath.Clean(dir)
	s.exportPicker.cwd = dir
	s.exportPicker.rows = nil
	s.exportPicker.idx = 0
	s.exportPicker.err = ""
	s.exportPicker.overwrite = false
	return pickerLoadCmd(dir)
}

func (s *sessionsScreen) updateExportPicker(msg tea.KeyMsg) tea.Cmd {
	p := s.exportPicker

	// Typing modes hand the key to the text input. Enter commits;
	// esc returns to navigation.
	if p.mode == pickerPath || p.mode == pickerFilename {
		switch msg.Type {
		case tea.KeyEscape:
			p.mode = pickerNav
			p.input.Blur()
			return nil
		case tea.KeyEnter:
			value := strings.TrimSpace(p.input.Value())
			p.input.Blur()
			switch p.mode {
			case pickerPath:
				if value == "" {
					p.mode = pickerNav
					return nil
				}
				p.mode = pickerNav
				return s.runPickerLoad(exportPickerExpandPath(value))
			case pickerFilename:
				if value == "" {
					p.mode = pickerNav
					return nil
				}
				p.filename = value
				p.overwrite = false
				p.mode = pickerNav
				return s.commitExport()
			}
		}
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(msg)
		return cmd
	}

	// Navigation.
	switch {
	case key.Matches(msg, s.keys.Up):
		if p.idx > 0 {
			p.idx--
		}
		return nil
	case key.Matches(msg, s.keys.Down):
		if p.idx < len(p.rows)-1 {
			p.idx++
		}
		return nil
	case key.Matches(msg, s.keys.PrevBackend):
		return s.pickerLeave()
	case key.Matches(msg, s.keys.NextBackend):
		return s.pickerEnter()
	case msg.Type == tea.KeyEnter:
		return s.commitExport()
	case msg.String() == "/":
		p.mode = pickerPath
		p.input.Placeholder = "~/Desktop/reports"
		p.input.SetValue(p.cwd)
		p.input.CursorEnd()
		return p.input.Focus()
	case msg.String() == "f":
		p.mode = pickerFilename
		p.input.Placeholder = "filename.md"
		p.input.SetValue(p.filename)
		p.input.CursorEnd()
		return p.input.Focus()
	case msg.String() == "esc", msg.String() == "q":
		s.exportPicker = nil
		s.note = ""
		return nil
	}
	// Numbered shortcuts.
	for _, sc := range p.help {
		if sc.key == msg.String() {
			return s.runPickerLoad(sc.path)
		}
	}
	return nil
}

func (s *sessionsScreen) pickerEnter() tea.Cmd {
	p := s.exportPicker
	if p.idx >= len(p.rows) {
		return nil
	}
	row := p.rows[p.idx]
	if !row.isDir {
		return nil
	}
	target := filepath.Join(p.cwd, strings.TrimSuffix(row.name, "/"))
	return s.runPickerLoad(target)
}

func (s *sessionsScreen) pickerLeave() tea.Cmd {
	p := s.exportPicker
	parent := filepath.Dir(p.cwd)
	if parent == p.cwd {
		return nil
	}
	return s.runPickerLoad(parent)
}

func (s *sessionsScreen) commitExport() tea.Cmd {
	p := s.exportPicker
	if p.filename == "" {
		p.err = "no filename — press f to set one"
		return nil
	}
	if p.cwd == "" {
		p.err = "no directory"
		return nil
	}
	// The listing is already in memory, so the common clash is caught without
	// touching the disk; writeExport's O_EXCL covers the rest.
	if !p.overwrite && p.hasFile(p.filename) {
		p.overwrite = true
		p.err = p.filename + " exists — enter again to overwrite"
		return nil
	}
	out := filepath.Join(p.cwd, p.filename)
	overwrite := p.overwrite
	s.exportPicker = nil
	s.note = "exporting…"
	return s.bg.track(exportAtCmd(p.sess, p.cost, out, overwrite))
}

func (p *exportPickerState) hasFile(name string) bool {
	for _, r := range p.rows {
		if !r.isDir && r.name == name {
			return true
		}
	}
	return false
}

// exportAtCmd renders sess → markdown and writes it to out. The path
// is explicit (selected by the picker or by `swrm export -o`) so the
// same code serves both. Without overwrite an existing file is an error.
func exportAtCmd(sess adapter.Session, cost float64, out string, overwrite bool) tea.Cmd {
	return func() tea.Msg {
		a, ok := adapter.ByID(sess.CLI)
		if !ok {
			return exportDoneMsg{err: fmt.Errorf("no adapter for %s", sess.CLI)}
		}
		msgs, err := a.Messages(context.Background(), sess)
		if err != nil {
			return exportDoneMsg{err: err}
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return exportDoneMsg{err: err}
		}
		if err := writeExport(out, export.Markdown(sess, msgs, cost), overwrite); err != nil {
			return exportDoneMsg{err: err}
		}
		abs, _ := filepath.Abs(out)
		return exportDoneMsg{path: abs}
	}
}

// exportPickerExpandPath resolves "~" and "~/" prefixes; everything
// else passes through verbatim. We don't shell out — `eval` would
// trust a path more than an export destination deserves.
func exportPickerExpandPath(p string) string {
	if p == "" || p[0] != '~' {
		return p
	}
	home, _ := config.UserHome()
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// viewExportPicker is the inline render of the picker state — same
// one-screen shape as the handoff, no separate screen id.
func (s *sessionsScreen) viewExportPicker(f Frame) string {
	t := f.T
	p := s.exportPicker
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(t.CLI("export to ").Render("export to "))
	b.WriteString(t.Dim.Render(clip(adapter.StripControls(p.cwd), max(10, f.Width-10))))
	b.WriteString("\n")
	for i, sc := range p.help {
		if i > 0 {
			b.WriteString(t.Dim.Render(" · "))
		}
		fmt.Fprintf(&b, "%s%s", t.Dim.Render(sc.key+" "), t.Dim.Render(sc.label))
	}
	b.WriteString("\n")
	// Header, shortcuts, a blank, the filename and the keys take five lines.
	rows := f.Height - 5
	if p.err != "" {
		msg := wrapped(t.Dim, "⚠ ", p.err, f.Width)
		b.WriteString(msg + "\n")
		rows -= lineCount(msg)
	}
	switch p.mode {
	case pickerPath, pickerFilename:
		b.WriteString(p.input.View())
	case pickerNav:
		if p.idx >= len(p.rows) {
			p.idx = 0
		}
		start, end := listWindow(p.idx, len(p.rows), max(1, rows))
		for i := start; i < end; i++ {
			row := p.rows[i]
			marker := "  "
			if i == p.idx {
				marker = "› "
			}
			line := clip(marker+adapter.StripControls(row.name), max(10, f.Width))
			if i == p.idx {
				b.WriteString(t.Highlight.Render(line))
			} else if row.isDir {
				b.WriteString(line)
			} else {
				b.WriteString(t.Dim.Render(line))
			}
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(&b, "\n%s%s\n", t.Dim.Render("filename: "), p.filename)
	hint := "↑/↓ select  ←/→ parent/open  enter save  /  path  f  filename  esc cancel"
	switch p.mode {
	case pickerPath:
		hint = "enter go there  esc back"
	case pickerFilename:
		hint = "enter save  esc back"
	}
	b.WriteString(t.Dim.Render(hint))
	return b.String()
}

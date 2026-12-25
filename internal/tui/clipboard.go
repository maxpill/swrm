// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"os/exec"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// copiedMsg reports a finished copy to the clipboard.
type copiedMsg struct {
	what string
	err  error
	// osc52 is text no tool could copy: the root asks the terminal to.
	osc52 string
}

// copyCmd puts text on the system clipboard with the tool the session has. It
// runs a process, so it never runs in Update.
func copyCmd(text, what string) tea.Cmd {
	return func() tea.Msg { return copyWith(clipboardTools(runtime.GOOS, os.Getenv), text, what)() }
}

// clipboardTools are the copy commands for this session, in the order to try.
func clipboardTools(goos string, getenv func(string) string) [][]string {
	if goos == "darwin" {
		return [][]string{{"pbcopy"}}
	}
	var tools [][]string
	if getenv("WAYLAND_DISPLAY") != "" {
		tools = append(tools, []string{"wl-copy"})
	}
	if getenv("DISPLAY") != "" {
		tools = append(tools, []string{"xclip", "-selection", "clipboard"}, []string{"xsel", "--clipboard", "--input"})
	}
	return tools
}

// copyWith tries each tool until one works, else leaves it to the terminal.
func copyWith(tools [][]string, text, what string) tea.Cmd {
	return func() tea.Msg {
		for _, c := range tools {
			if _, err := exec.LookPath(c[0]); err != nil {
				continue
			}
			cmd := exec.Command(c[0], c[1:]...)
			cmd.Stdin = strings.NewReader(text)
			if cmd.Run() == nil {
				return copiedMsg{what: what}
			}
		}
		return copiedMsg{what: what, osc52: text}
	}
}

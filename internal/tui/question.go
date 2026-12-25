// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// question holds the keyboard until it is answered; esc backs out.
type question struct {
	title   string
	lines   []string
	answers []answer
}

type answer struct {
	key, label, about string
	do                func() tea.Cmd
}

// yesNo asks before anything is run or removed.
func yesNo(title string, yes func() tea.Cmd, lines ...string) *question {
	return &question{title: title, lines: lines, answers: []answer{{key: "y", label: "yes", do: yes}, {key: "n", label: "no"}}}
}

func (q *question) keys() []key.Binding {
	var out []key.Binding
	for _, a := range q.answers {
		out = append(out, key.NewBinding(key.WithKeys(a.key), key.WithHelp(a.key, a.label)))
	}
	return out
}

// answer reports what to do about a key and whether the question is over.
func (q *question) answer(msg tea.KeyMsg) (do func() tea.Cmd, done bool) {
	if msg.Type == tea.KeyEscape {
		return nil, true
	}
	i := slices.IndexFunc(q.answers, func(a answer) bool { return a.key == strings.ToLower(msg.String()) })
	if i < 0 {
		return nil, false
	}
	return q.answers[i].do, true
}

func (q *question) view(t *Theme, width int) []string {
	out := []string{wrapped(t.Warn, "  ", q.title, width)}
	for _, l := range q.lines {
		out = append(out, wrapped(t.Text, "    ", l, width))
	}
	choices := make([]string, 0, len(q.answers))
	for _, a := range q.answers {
		if a.about != "" {
			out = append(out, wrapped(t.Text, "    ", a.key+"  "+pad(a.label, 10)+a.about, width))
			continue
		}
		choices = append(choices, a.key+" "+t.Faint.Render(a.label))
	}
	if len(choices) > 0 {
		out = append(out, "    "+strings.Join(choices, t.Faint.Render(" · ")))
	}
	return strings.Split(strings.Join(out, "\n"), "\n")
}

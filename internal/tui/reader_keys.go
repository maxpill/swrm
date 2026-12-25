// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
)

type readerKeys struct {
	Up, Down                 key.Binding
	PageUp, PageDown         key.Binding
	HalfUp, HalfDown         key.Binding
	Top, Bottom              key.Binding
	PrevMsg, NextMsg         key.Binding
	PrevPrompt, NextPrompt   key.Binding
	PrevSession, NextSession key.Binding
	Search                   key.Binding
	NextMatch, PrevMatch     key.Binding
	Raw                      key.Binding
	Detail, Expand, Rail     key.Binding
	Reload                   key.Binding
	Copy                     key.Binding
	Export                   key.Binding
	Fork                     key.Binding
	Handoff                  key.Binding
	Open                     key.Binding
	Help                     key.Binding
	Back                     key.Binding
}

// readerHelpMsg asks the root for the key reference, the reader's keys first.
type readerHelpMsg struct{}

func newReaderKeys() readerKeys {
	return readerKeys{
		Up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "scroll")),
		Down:   key.NewBinding(key.WithKeys("down", "j")),
		PageUp: key.NewBinding(key.WithKeys("pgup"), key.WithHelp("pgup/pgdn", "page")),
		// Half-page paging is ctrl+u/ctrl+d, never bare u/d: u means undo-trash
		// on the list and a key must not mean two things.
		HalfUp:      key.NewBinding(key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u/d", "half page")),
		HalfDown:    key.NewBinding(key.WithKeys("ctrl+d")),
		PageDown:    key.NewBinding(key.WithKeys("pgdown")),
		Top:         key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g/G", "ends")),
		Bottom:      key.NewBinding(key.WithKeys("G", "end")),
		PrevMsg:     key.NewBinding(key.WithKeys("["), key.WithHelp("[/]", "message")),
		NextMsg:     key.NewBinding(key.WithKeys("]")),
		PrevPrompt:  key.NewBinding(key.WithKeys("{"), key.WithHelp("{/}", "prompts")),
		NextPrompt:  key.NewBinding(key.WithKeys("}")),
		PrevSession: key.NewBinding(key.WithKeys("K"), key.WithHelp("J/K", "next/prev session")),
		NextSession: key.NewBinding(key.WithKeys("J")),
		Search:      key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "find")),
		NextMatch:   key.NewBinding(key.WithKeys("n"), key.WithHelp("n/N", "next/prev match")),
		PrevMatch:   key.NewBinding(key.WithKeys("N")),
		Raw:         key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "markdown")),
		Detail:      key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "detail")),
		Expand:      key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "expand")),
		Rail:        key.NewBinding(key.WithKeys("b"), key.WithHelp("b", "prompt rail")),
		Reload:      key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload")),
		Copy:        key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy message")),
		Export:      key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "export md")),
		Fork:        key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "fork here")),
		Handoff:     key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "continue elsewhere")),
		Open:        key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "resume")),
		Help:        key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "keys")),
		Back:        key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc", "back")),
	}
}

var readerBindings = newReaderKeys()

// readerViewportKeys strips the viewport's defaults. Its stock keymap binds
// u, d, b and f, each of which already means something else here, and a key
// that scrolls a pane nobody documented is a key with two meanings.
func readerViewportKeys() viewport.KeyMap {
	return viewport.KeyMap{
		Up:       readerBindings.Up,
		Down:     readerBindings.Down,
		PageUp:   readerBindings.PageUp,
		PageDown: readerBindings.PageDown,
		HalfPageUp: key.NewBinding(
			key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u", "½ page up")),
		HalfPageDown: key.NewBinding(
			key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "½ page down")),
	}
}

func (r *reader) keys() []key.Binding {
	if r.searching {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "keep")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		}
	}
	if r.confirmFork {
		return []key.Binding{key.NewBinding(key.WithKeys("y"), key.WithHelp("y/n", "confirm fork"))}
	}
	k := readerBindings
	// The keys nobody would guess; help has the rest.
	keys := []key.Binding{k.Back, k.PrevPrompt, k.Expand, k.Detail, k.Search}
	if len(r.matches) > 0 {
		keys = append(keys, k.NextMatch)
	}
	return append(keys, k.Open, k.Help)
}

func (r *reader) status() string {
	t := r.t
	if r.err != nil {
		return t.Err.Render(r.err.Error())
	}
	if r.loading && len(r.msgs) == 0 {
		return t.Dim.Render("reading the transcript…")
	}
	parts := []string{"no messages"}
	if len(r.msgs) > 0 {
		parts[0] = fmt.Sprintf("message %d/%d · %d%%", r.cursorMsg+1, len(r.msgs), int(r.vp.ScrollPercent()*100))
	}
	if r.query != "" {
		if len(r.matches) == 0 {
			parts = append(parts, fmt.Sprintf("no line matches %q", r.query))
			if r.searching {
				parts = append(parts, "enter looks in folded text too")
			}
		} else {
			parts = append(parts, fmt.Sprintf("match %d/%d", r.matchAt+1, len(r.matches)))
		}
	}
	if r.raw {
		parts = append(parts, "raw")
	}
	if r.detail != detailNormal {
		parts = append(parts, r.detail.String())
	}
	if r.behind {
		parts = append(parts, "new turns · r")
	}
	if r.note != "" {
		parts = append(parts, r.note)
	}
	return t.Dim.Render(strings.Join(parts, " · "))
}

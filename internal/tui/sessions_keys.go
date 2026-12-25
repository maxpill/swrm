// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"github.com/charmbracelet/bubbles/key"
)

type sessionsKeys struct {
	Up, Down, Top, Bottom    key.Binding
	PageUp, PageDown         key.Binding
	HalfUp, HalfDown         key.Binding
	Open, Export, Handoff    key.Binding
	Fork                     key.Binding
	Filter, Tag, Accounts    key.Binding
	Pin, Trash, Order        key.Binding
	Rescan, Undo, Scope      key.Binding
	PrevBackend, NextBackend key.Binding
	Read                     key.Binding
}

func newSessionsKeys() sessionsKeys {
	return sessionsKeys{
		Up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Down:     key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		PageUp:   key.NewBinding(key.WithKeys("pgup"), key.WithHelp("pgup/pgdn", "page")),
		PageDown: key.NewBinding(key.WithKeys("pgdown")),
		HalfUp:   key.NewBinding(key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u/d", "½ page")),
		HalfDown: key.NewBinding(key.WithKeys("ctrl+d")),
		Top:      key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top")),
		Bottom:   key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom")),
		Open:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "resume")),
		Fork:     key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "fork in new tab")),
		Filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "search")),
		Scope:    key.NewBinding(key.WithKeys("."), key.WithHelp(".", "this project")),
		Tag:      key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "tag")),
		Pin:      key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "pin")),
		Trash:    key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "trash")),
		Undo:     key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "undo trash")),
		Rescan:   key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "rescan")),
		Order:    key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "recent/cost")),
		Export:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "export md")),
		Read:     key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "whole chat")),
		Accounts: key.NewBinding(key.WithKeys("@"), key.WithHelp("@", "profiles")),
		Handoff: key.NewBinding(key.WithKeys("c"),
			key.WithHelp("c", "continue in…")),
		PrevBackend: key.NewBinding(key.WithKeys("left", "h"),
			key.WithHelp("←/→", "backend")),
		NextBackend: key.NewBinding(key.WithKeys("right", "l")),
	}
}

func (s *sessionsScreen) Status() string {
	if s.forkList != nil && s.forkList.loading {
		return s.spin.View() + s.t.Dim.Render(" reading the conversation before fork…")
	}
	if h := s.handoff; h != nil {
		out := s.t.Dim.Render("continue in ") + s.t.CLI(h.cli()).Render(h.target())
		if t, ok := h.current(); ok {
			out += s.t.Dim.Render(" · " + string(h.mode(t)))
		}
		return out
	}
	if s.reader != nil {
		return s.reader.status()
	}
	if s.resuming {
		return s.t.Dim.Render(s.note)
	}
	if s.scanning > 0 {
		return s.spin.View() + s.t.Dim.Render(" scanning · "+plural(s.countSessions(), "session"))
	}
	if s.accountPicker != nil {
		return s.t.Dim.Render("what each CLI starts as")
	}
	note := plural(s.countSessions(), "session")
	if s.queryErr != nil {
		return s.t.Err.Render(s.queryErr.Error())
	}
	if desc := s.query.Describe(); desc != "" {
		// Describe names the filters that are applied rather than echoing the
		// raw input, so `cli:codex after:7d` reads as "codex · since Jul 31".
		note += " matching " + desc
	}
	if s.scope != "" {
		note += " in " + tildePath(s.scope, s.home)
	}
	if s.indexing {
		return s.spin.View() + s.t.Dim.Render(" "+note+" · reading conversations…")
	}
	if s.note != "" {
		note += " · " + s.note
	}
	return s.t.Dim.Render(note)
}

func (s *sessionsScreen) Keys() []key.Binding {
	if s.forkList != nil {
		if s.forkList.loading || s.forkList.err != nil {
			return []key.Binding{key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))}
		}
		return forkKeys()
	}
	if h := s.handoff; h != nil {
		switch {
		case h.full != nil:
			return []key.Binding{
				key.NewBinding(key.WithKeys("up"), key.WithHelp("↑/↓", "scroll")),
				key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			}
		case h.noting:
			return []key.Binding{
				key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "keep the note")),
				key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "done")),
			}
		case h.finding:
			return []key.Binding{
				key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "keep the filter")),
				key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear")),
			}
		case h.summarizing:
			return []key.Binding{key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "stop the summary"))}
		}
		return []key.Binding{
			key.NewBinding(key.WithKeys("up"), key.WithHelp("↑/↓", "target")),
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "launch")),
			key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "note")),
			key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "summarize")),
			key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "preview")),
			key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		}
	}
	if s.reader != nil {
		if s.tour != nil && len(s.tour.keys) > 1 {
			return tourKeys(s.reader.keys())
		}
		return s.reader.keys()
	}
	if s.filtering {
		return []key.Binding{
			key.NewBinding(key.WithKeys("up"), key.WithHelp("↑/↓", "move")),
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "keep")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear")),
		}
	}
	if s.tagging {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "apply")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		}
	}
	if s.confirmTrash {
		return []key.Binding{key.NewBinding(key.WithKeys("y"), key.WithHelp("y/n", "confirm trash"))}
	}
	if s.accountPicker != nil {
		return []key.Binding{
			key.NewBinding(key.WithKeys("up"), key.WithHelp("↑/↓", "select")),
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "make default")),
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "next account")),
			key.NewBinding(key.WithKeys("3"), key.WithHelp("3", "manage")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		}
	}
	if s.exportPicker != nil {
		switch s.exportPicker.mode {
		case pickerPath:
			return []key.Binding{
				key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "go there")),
				key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			}
		case pickerFilename:
			return []key.Binding{
				key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save")),
				key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			}
		}
		return []key.Binding{
			key.NewBinding(key.WithKeys("up"), key.WithHelp("↑/↓", "select")),
			key.NewBinding(key.WithKeys("left"), key.WithHelp("←/→", "parent/open folder")),
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save here")),
			key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "path")),
			key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "filename")),
			key.NewBinding(key.WithKeys("1", "2", "3", "4"), key.WithHelp("1-4", "shortcuts")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		}
	}
	if s.onNewChat() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "launch")),
			s.keys.PrevBackend, s.keys.Accounts, s.keys.Filter,
		}
	}
	scope := s.keys.Scope
	if s.scope != "" {
		scope.SetHelp(".", "all projects")
	}
	open := s.keys.Open
	if s.cursor >= 0 && s.cursor < len(s.rows) && s.rows[s.cursor].inside {
		open.SetHelp("enter", "read")
	}
	keys := []key.Binding{open, s.keys.Read, s.keys.Filter, scope, s.keys.Handoff}
	if s.lastTrashed != nil {
		return append(keys, s.keys.Undo)
	}
	return append(keys, s.keys.Fork)
}

// helpKeys is every list key, whatever row the cursor is on.
func (s *sessionsScreen) helpKeys() []key.Binding {
	return []key.Binding{
		s.keys.Open, s.keys.Read, peekUp, s.keys.Handoff, s.keys.Fork, s.keys.Export,
		s.keys.Filter, s.keys.Scope, s.keys.Accounts, s.keys.Pin, s.keys.Tag,
		s.keys.Trash, s.keys.Undo, s.keys.Order, s.keys.Rescan, s.keys.PrevBackend,
	}
}

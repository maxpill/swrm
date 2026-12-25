// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// form is a small vertical field stack, used by the Manage screen to author
// store entries and by the clis screen for profiles.
//
// The key contract is chosen to keep "one key means one thing" intact:
//
//	↑/↓      move between fields — a form has no list, so ↑/↓ keeps meaning
//	         "move within what you are in"
//	enter    advance; submit on the last field
//	ctrl+s   submit from anywhere
//	esc      cancel
//	space    cycle a choice field; an ordinary character in a text field
//
// tab is deliberately unbound. The root claims it whenever Capturing() is
// false, and a screen-level tab binding only fires while a text input has
// focus — the session filter's name/content toggle is the one sanctioned case.
// ctrl+←/→ still leaves the screen, discarding a half-typed form, which is what
// backing out of a screen means.
type formField struct {
	label string
	help  string
	input textinput.Model
	// stored is the value the field was opened on and opened is what the input
	// made of it: an input holds no newline or tab.
	stored, opened string
	// choices makes this a choice field rather than a text one.
	choices  []string
	choice   int
	required bool
	validate func(string) error
}

type form struct {
	t     *Theme
	title string
	// onChange is called after every keystroke, for a live preview — the policy
	// form uses it to evaluate a rule against a test command before saving.
	onChange func(*form)
	fields   []formField
	focus    int
	err      string
	preview  string
	// keepMatch is a stored rule's patterns, kept verbatim while the patterns field is untouched.
	keepMatch []string
}

// formKeys is the footer under an open form.
func formKeys() []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "next/submit")),
		key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "save")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	}
}

// textField is a free-text field.
func textField(t *Theme, label, placeholder, value string, required bool, validate func(string) error) formField {
	in := newTextInput(t, placeholder)
	in.CharLimit = 0 // SetValue would cut a long env list or args and the save would store the stump
	in.SetValue(value)
	return formField{label: label, input: in, stored: value, opened: in.Value(), required: required, validate: validate}
}

// choiceField cycles a fixed set with space.
func choiceField(label string, choices []string, selected int) formField {
	return formField{label: label, choices: choices, choice: selected, help: "space cycles"}
}

func newForm(t *Theme, title string, fields ...formField) *form {
	f := &form{t: t, title: title, fields: fields}
	f.focusField(0)
	return f
}

func (f *form) focusField(i int) {
	for j := range f.fields {
		f.fields[j].input.Blur()
	}
	if i < 0 || i >= len(f.fields) {
		return
	}
	f.focus = i
	if f.fields[i].choices == nil {
		f.fields[i].input.Focus()
	}
}

// setWidth fits the fields to the terminal, less marker, label and cursor.
func (f *form) setWidth(width int) {
	for i := range f.fields {
		setInputWidth(&f.fields[i].input, width-f.labelWidth()-7)
	}
}

func (f *form) labelWidth() int {
	w := 0
	for _, fld := range f.fields {
		w = max(w, len(fld.label))
	}
	return w
}

// Values returns each field's current value, choices included. An untouched
// field is what was stored, verbatim.
func (f *form) Values() []string {
	out := make([]string, len(f.fields))
	for i, fld := range f.fields {
		if fld.choices != nil {
			out[i] = fld.choices[fld.choice]
			continue
		}
		if out[i] = fld.stored; fld.input.Value() != fld.opened {
			out[i] = strings.TrimSpace(fld.input.Value())
		}
	}
	return out
}

// named is Values by field label.
func (f *form) named() map[string]string {
	out := make(map[string]string, len(f.fields))
	for i, v := range f.Values() {
		out[f.fields[i].label] = v
	}
	return out
}

// Value returns one field by index.
func (f *form) Value(i int) string {
	vals := f.Values()
	if i < 0 || i >= len(vals) {
		return ""
	}
	return vals[i]
}

// validate checks every field, reporting the first problem.
func (f *form) validate() error {
	for i, fld := range f.fields {
		v := f.Value(i)
		if fld.required && v == "" {
			return fmt.Errorf("%s is required", fld.label)
		}
		if fld.validate != nil && v != "" {
			if err := fld.validate(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// Update handles a key. submitted is true when the form is complete and valid;
// cancelled when the user backed out.
func (f *form) Update(msg tea.KeyMsg) (submitted, cancelled bool, cmd tea.Cmd) {
	switch msg.String() {
	case "esc":
		return false, true, nil
	case "ctrl+s":
		if err := f.validate(); err != nil {
			f.err = err.Error()
			return false, false, nil
		}
		return true, false, nil
	case "up", "shift+tab":
		f.err = ""
		f.focusField(max(0, f.focus-1))
		return false, false, nil
	case "down":
		f.err = ""
		f.focusField(min(len(f.fields)-1, f.focus+1))
		return false, false, nil
	case "enter":
		f.err = ""
		if f.focus < len(f.fields)-1 {
			f.focusField(f.focus + 1)
			return false, false, nil
		}
		if err := f.validate(); err != nil {
			f.err = err.Error()
			return false, false, nil
		}
		return true, false, nil
	}

	cur := &f.fields[f.focus]
	if cur.choices != nil {
		// A choice field consumes space and the arrows; anything else is ignored
		// rather than typed into a field that has no text.
		switch msg.String() {
		case " ", "right", "l":
			cur.choice = (cur.choice + 1) % len(cur.choices)
		case "left", "h":
			cur.choice = (cur.choice - 1 + len(cur.choices)) % len(cur.choices)
		}
		if f.onChange != nil {
			f.onChange(f)
		}
		return false, false, nil
	}
	cur.input, cmd = cur.input.Update(msg)
	if f.onChange != nil {
		f.onChange(f)
	}
	return false, false, cmd
}

func (f *form) View(width int) string {
	t := f.t
	var b strings.Builder
	b.WriteString("  " + t.Title.Render(f.title) + "\n\n")

	labelWidth := f.labelWidth()
	for i, fld := range f.fields {
		marker := "  "
		if i == f.focus {
			marker = t.Cursor.Render("❯ ")
		}
		label := t.Dim.Render(pad(fld.label, labelWidth))
		var value string
		switch {
		case fld.choices != nil:
			parts := make([]string, len(fld.choices))
			for j, c := range fld.choices {
				if j == fld.choice {
					parts[j] = t.TabActive.Render(c)
				} else {
					parts[j] = t.Faint.Render(c)
				}
			}
			value = strings.Join(parts, t.Faint.Render(" / "))
		case i == f.focus:
			value = fld.input.View()
		case fld.input.Value() == "":
			value = t.Faint.Render("—")
		default:
			value = fld.input.Value()
		}
		fmt.Fprintf(&b, "  %s%s  %s", marker, label, value)
		if i == f.focus && fld.help != "" {
			b.WriteString("   " + t.Faint.Render(fld.help))
		}
		b.WriteString("\n")
	}

	if f.preview != "" {
		b.WriteString("\n" + wrapped(lipgloss.NewStyle(), "  ", f.preview, width) + "\n")
	}
	if f.err != "" {
		b.WriteString("\n" + wrapped(t.Err, "  ", f.err, width) + "\n")
	}
	b.WriteString("\n  " + t.Faint.Render("↑/↓ field · enter next/submit · ctrl+s submit · esc cancel"))
	return b.String()
}

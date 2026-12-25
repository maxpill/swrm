// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// form is a small vertical field stack, used by the Manage screen to author
// store entries, by the clis screen for profiles and by the loop screen.
//
// The key contract is chosen to keep "one key means one thing" intact:
//
//	↑/↓      move between fields — a form has no list, so ↑/↓ keeps meaning
//	         "move within what you are in"
//	enter    advance; submit on the last field
//	ctrl+s   submit from anywhere
//	esc      cancel
//	space    cycle a choice field; an ordinary character in a text field
//	←/→      step a choice or a number
//
// An area keeps enter for a new line, and ↑/↓ leave it only from its first and
// last line.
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
	// choices makes this a choice field rather than a text one, area one of
	// many lines, and most a number up to it.
	choices []string
	choice  int
	area    *textarea.Model
	rows    int
	n, most int
	// head is a heading above the field, note what always stands beside it.
	head, note string
	required   bool
	validate   func(string) error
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

// areaField is a text of many lines, up to rows of them on screen.
func areaField(t *Theme, label, placeholder, value string, rows int) formField {
	in := textarea.New()
	in.Placeholder, in.Prompt, in.ShowLineNumbers = placeholder, "", false
	in.CharLimit, in.MaxHeight = 0, 0
	look := textarea.Style{Text: t.Text, CursorLine: t.Text, Placeholder: t.Faint}
	in.FocusedStyle, in.BlurredStyle = look, look
	in.SetValue(value)
	in.Blur()
	f := formField{label: label, area: &in, rows: rows, required: true}
	f.growArea()
	return f
}

// countField is a number from 0 to most.
func countField(label, note string, n, most int) formField {
	return formField{label: label, note: note, n: n, most: most, help: "a digit or ←/→"}
}

func newForm(t *Theme, title string, fields ...formField) *form {
	f := &form{t: t, title: title, fields: fields}
	f.focusField(0)
	return f
}

func (f *form) focusField(i int) {
	for j := range f.fields {
		f.fields[j].input.Blur()
		if a := f.fields[j].area; a != nil {
			a.Blur()
		}
	}
	if i < 0 || i >= len(f.fields) {
		return
	}
	f.focus = i
	switch fld := &f.fields[i]; {
	case fld.area != nil:
		fld.area.Focus()
	case fld.choices == nil && fld.most == 0:
		fld.input.Focus()
	}
}

// setWidth fits the fields to the terminal, less marker, label and cursor.
func (f *form) setWidth(width int) {
	for i := range f.fields {
		if a := f.fields[i].area; a != nil {
			a.SetWidth(max(10, width-f.labelWidth()-7))
			f.fields[i].growArea()
			continue
		}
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
		switch {
		case fld.choices != nil:
			out[i] = fld.choices[fld.choice]
			continue
		case fld.area != nil:
			out[i] = strings.TrimSpace(fld.area.Value())
			continue
		case fld.most > 0:
			out[i] = strconv.Itoa(fld.n)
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
	// Text that came in at once is no key: the word "down" typed fast is no arrow.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		msg.Paste = true
	}
	name := msg.String()
	if a := f.fields[f.focus].area; a != nil && takesKey(a, name) {
		f.err = ""
		// Grown before the key: the view follows the cursor within the height it has.
		a.SetHeight(f.fields[f.focus].rows)
		*a, cmd = a.Update(msg)
		f.fields[f.focus].growArea()
		return false, false, cmd
	}
	switch name {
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
	if cur.most > 0 {
		cur.countKey(name, msg.Runes)
		return false, false, nil
	}
	if cur.choices != nil {
		// A choice field consumes space and the arrows; anything else is ignored
		// rather than typed into a field that has no text.
		switch name {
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

// areaRows is the least height of an area, so it looks like one when empty.
const areaRows = 3

// growArea makes an area as tall as its text, within its bounds.
func (fld *formField) growArea() {
	n := lineCount(flow(fld.area.Value()+"_", fld.area.Width()))
	fld.area.SetHeight(min(max(n, areaRows), fld.rows))
	// It scrolls to the cursor only over what it drew last.
	_ = fld.area.View()
	*fld.area, _ = fld.area.Update(nil)
}

// takesKey reports a key that an area handles itself: every one but those that
// end the form or leave the field.
func takesKey(a *textarea.Model, name string) bool {
	line := a.LineInfo()
	switch name {
	case "esc", "ctrl+s", "shift+tab":
		return false
	case "up":
		return a.Line() > 0 || line.RowOffset > 0
	case "down":
		return a.Line() < a.LineCount()-1 || line.RowOffset < line.Height-1
	}
	return true
}

// countKey takes digits, a step or backspace; a digit that would pass most
// starts the number anew.
func (fld *formField) countKey(name string, text []rune) {
	switch name {
	case "right", "l", "+":
		fld.n = min(fld.most, fld.n+1)
	case "left", "h", "-":
		fld.n = max(0, fld.n-1)
	case "backspace":
		fld.n /= 10
	default:
		for _, r := range text {
			if r < '0' || r > '9' {
				return
			}
			d := int(r - '0')
			if fld.n = fld.n*10 + d; fld.n > fld.most {
				fld.n = d
			}
		}
	}
}

func (f *form) View(width int) string {
	lines, _, _ := f.body()
	return strings.Join(lines, "\n") + "\n" + f.foot(width)
}

// fit is View in height rows: the fields scroll with the focused one in view
// and the foot, which carries the error, stays.
func (f *form) fit(width, height int) string {
	lines, first, last := f.body()
	foot := f.foot(width)
	if room := max(1, height-lineCount(foot)); len(lines) > room {
		start := min(max(0, last+2-room), first, len(lines)-room)
		if left := len(lines) - start - room; left > 0 {
			foot = "  " + f.t.Faint.Render(fmt.Sprintf("↓ %d more", left)) + foot
		}
		lines = lines[start : start+room]
	}
	return strings.Join(lines, "\n") + "\n" + foot
}

// body is the title and the fields, with the first and last row of the focused one.
func (f *form) body() (lines []string, first, last int) {
	t := f.t
	lines = []string{"  " + t.Title.Render(f.title), ""}
	labelWidth := f.labelWidth()
	for i, fld := range f.fields {
		if fld.head != "" {
			lines = append(lines, "", "  "+t.Dim.Render(fld.head))
		}
		marker := "  "
		if i == f.focus {
			marker = t.Cursor.Render("❯ ")
		}
		value := strings.Split(f.value(i), "\n")
		at := len(lines)
		says := "  " + marker + t.Dim.Render(pad(fld.label, labelWidth)) + "  " + value[0]
		if fld.note != "" {
			says += "   " + t.Dim.Render(fld.note)
		}
		if i == f.focus && fld.help != "" {
			says += "   " + t.Faint.Render(fld.help)
		}
		lines = append(lines, says)
		for _, more := range value[1:] {
			lines = append(lines, strings.Repeat(" ", labelWidth+6)+more)
		}
		if i == f.focus {
			first, last = at, len(lines)-1
		}
	}
	return lines, first, last
}

func (f *form) value(i int) string {
	t, fld := f.t, f.fields[i]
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
		return strings.Join(parts, t.Faint.Render(" / "))
	case fld.area != nil:
		return fld.area.View()
	case fld.most > 0:
		ink := t.TabActive
		if fld.n == 0 {
			ink = t.Faint
		}
		// Padded outside the style, which underlines.
		return ink.Render(strconv.Itoa(fld.n)) + strings.Repeat(" ", len(strconv.Itoa(fld.most))-len(strconv.Itoa(fld.n)))
	case i == f.focus:
		return fld.input.View()
	case fld.input.Value() == "":
		return t.Faint.Render("—")
	}
	return fld.input.Value()
}

func (f *form) foot(width int) string {
	t := f.t
	var b strings.Builder
	if f.preview != "" {
		b.WriteString("\n" + wrapped(lipgloss.NewStyle(), "  ", f.preview, width) + "\n")
	}
	if f.err != "" {
		b.WriteString("\n" + wrapped(t.Err, "  ", f.err, width) + "\n")
	}
	enter := "enter next/submit"
	if f.fields[f.focus].area != nil {
		enter = "enter new line"
	}
	b.WriteString("\n  " + t.Faint.Render("↑/↓ field · "+enter+" · ctrl+s submit · esc cancel"))
	return b.String()
}

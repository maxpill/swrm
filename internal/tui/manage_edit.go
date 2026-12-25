// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// Authoring flows: n creates, e edits, d removes.

// manageMutatedMsg reports the result of a store write.
type manageMutatedMsg struct {
	what string
	err  error
	seq  int // the form submit this answers; 0 for a write no form started
}

// openNewForm builds the "create" form for the current tab.
func (m *manageScreen) openNewForm() tea.Cmd {
	t := m.t
	switch m.tab {
	case tabMCP:
		m.form = newForm(t, "new MCP server",
			textField(t, "name", "tavily", "", true, func(v string) error {
				if v == "" {
					return fmt.Errorf("required")
				}
				return nil
			}),
			textField(t, "command", "npx", "", false, nil),
			textField(t, "args", "-y tavily-mcp", "", false, func(v string) error {
				_, err := store.SplitArgs(v)
				return err
			}),
			textField(t, "url", "https://… (for remote servers)", "", false, nil),
			textField(t, "env names", "TAVILY_API_KEY (comma-separated)", "", false, func(v string) error {
				_, err := store.ParseEnvNames(v)
				return err
			}),
		)
	case tabSkills:
		m.form = newForm(t, "new skill",
			textField(t, "name", "my-skill", "", true, func(v string) error {
				if v == "" {
					return fmt.Errorf("required")
				}
				return nil
			}),
			textField(t, "description", "when this skill should be used", "", false, nil),
		)
	case tabHooks:
		m.form = m.newPolicyForm(hooks.Rule{Decision: hooks.Deny})
	case tabMemory:
		m.form = newForm(t, "new memory topic",
			textField(t, "name", "project-my-app (kebab-case)", "", true, func(v string) error {
				if v == "" {
					return fmt.Errorf("required")
				}
				return nil
			}),
			textField(t, "type", "project (user, project, reference, feedback)", "project", true, func(v string) error {
				v = strings.ToLower(v)
				if !slices.Contains([]string{"user", "project", "reference", "feedback"}, v) {
					return fmt.Errorf("must be user, project, reference, or feedback")
				}
				return nil
			}),
			textField(t, "description", "short 1-line description", "", true, func(v string) error {
				if v == "" {
					return fmt.Errorf("required")
				}
				return nil
			}),
		)
	}
	m.formKind, m.editing = m.tab, ""
	m.form.setWidth(m.width)
	return textinput.Blink
}

// openEditForm schedules an asynchronous load of the selected item's
// current definition and returns a tea.Cmd: disk reads never run in Update.
func (m *manageScreen) openEditForm() tea.Cmd {
	items := m.items[m.tab]
	if len(items) == 0 {
		return nil
	}
	name, tab := items[m.cursor].name, m.tab
	return func() tea.Msg {
		switch tab {
		case tabMCP:
			defs, err := store.Default().LoadMCPDefs()
			if err != nil {
				return editFormFailedMsg{err: err}
			}
			def, ok := defs.Get(name)
			if !ok {
				return editFormFailedMsg{note: name + " is not a swrm-owned server"}
			}
			return editMCPFormMsg{name: name, def: def}
		case tabHooks:
			// The policy snapshot is already in memory after the
			// manage screen loaded. If somehow it isn't, refuse the
			// edit rather than re-read disk on Update.
			return editPolicyFormMsg{name: name}
		}
		return nil
	}
}

// editMCPFormMsg is delivered once an MCP server's definition has been
// read off disk and the edit form can be built without further I/O.
type editMCPFormMsg struct {
	name string
	def  store.MCPDef
}

// editPolicyFormMsg tells Update to open the policy edit form for a
// specific rule. The rule lookup is done against the in-memory
// snapshot, so receiving this message does no disk I/O.
type editPolicyFormMsg struct {
	name string
}

// editFormFailedMsg surfaces a load failure to the screen so the user
// sees the reason.
type editFormFailedMsg struct {
	err  error
	note string
}

// handleEditLoadedMsg is the message-receiver counterpart of
// openEditForm: the cmd runs in a goroutine, this runs on the Bubble
// Tea goroutine, and it must do no I/O.
//
// The load can land after the user has moved on: a form opened meanwhile is
// not replaced, and each form is built for its own tab, never for m.tab.
func (m *manageScreen) handleEditLoadedMsg(msg tea.Msg) {
	if _, failed := msg.(editFormFailedMsg); !failed && m.form != nil {
		return
	}
	switch v := msg.(type) {
	case editMCPFormMsg:
		m.buildMcpEditForm(v.name, v.def)
	case editPolicyFormMsg:
		m.buildPolicyEditForm(v.name)
	case editFormFailedMsg:
		if v.err != nil {
			m.err = v.err.Error()
		}
		if v.note != "" {
			m.note = v.note
		}
	}
}

func (m *manageScreen) buildMcpEditForm(name string, def store.MCPDef) {
	t := m.t
	m.form = newForm(t, "edit "+name,
		textField(t, "command", "npx", def.Command, false, nil),
		textField(t, "args", "-y tavily-mcp", store.JoinArgs(def.Args), false, func(v string) error {
			_, err := store.SplitArgs(v)
			return err
		}),
		textField(t, "url", "https://…", def.URL, false, nil),
		textField(t, "env names", "TAVILY_API_KEY", strings.Join(def.Env, ","), false, func(v string) error {
			_, err := store.ParseEnvNames(v)
			return err
		}),
	)
	m.formKind, m.editing, m.editingArgs = tabMCP, name, def.Args
	m.form.setWidth(m.width)
}

func (m *manageScreen) buildPolicyEditForm(name string) {
	if m.policySnapshot == nil {
		m.note = "policy not loaded yet — try again in a moment"
		return
	}
	rule, ok := m.policySnapshot.ByID(name)
	if !ok {
		m.note = "no rule " + name
		return
	}
	m.form = m.newPolicyForm(rule)
	m.formKind, m.editing = tabHooks, name
	m.form.setWidth(m.width)
}

// newPolicyForm builds the guard-rule form, including the live dry run.
//
// The test-command field is the point of the whole thing: a policy rule is
// otherwise unverifiable until the next time someone happens to run the command
// it was meant to stop. Explain is pure CPU over in-memory structs, so
// evaluating on every keystroke is legal inside Update — provided the
// policy itself is in memory too. m.policySnapshot holds the last
// loaded policy; re-reading the file on every keystroke would put disk
// I/O on Bubble Tea's Update path, which is the load-bearing rule this
// entire package documents.
func (m *manageScreen) newPolicyForm(rule hooks.Rule) *form {
	t := m.t
	decisions := []string{string(hooks.Deny), string(hooks.Ask), string(hooks.Allow)}
	selected := 0
	for i, d := range decisions {
		if hooks.Decision(d) == rule.Decision {
			selected = i
		}
	}
	kinds := []string{"glob", "regex"}
	kind := 0
	if rule.MatchType == "regex" {
		kind = 1
	}

	f := newForm(t, "guard rule",
		textField(t, "id", "no-rm-rf", rule.ID, true, nil),
		choiceField("decision", decisions, selected),
		// Semicolon-separated, not whitespace: "rm -rf *" is one glob, and
		// splitting it on spaces yields a bare "*" that matches every command.
		textField(t, "patterns", "rm -rf * ; rm -fr *", strings.Join(rule.Match, " ; "), true, nil),
		choiceField("match", kinds, kind),
		textField(t, "message", "why this is blocked", rule.Message, false, nil),
		textField(t, "targets", "codex,claude  (blank = every CLI)", strings.Join(rule.Targets, ","), false, nil),
		textField(t, "test command", "rm -rf /tmp/x", "", false, nil),
	)
	f.keepMatch = rule.Match
	f.onChange = func(f *form) {
		cmd := f.Value(6)
		if cmd == "" {
			f.preview = ""
			return
		}
		draft, err := policyRuleFrom(f)
		if err != nil {
			f.preview = t.Faint.Render("(" + err.Error() + ")")
			return
		}
		// Evaluate against an in-memory clone of the snapshot with the
		// draft added, so what is shown is what saving would do. The
		// snapshot is loaded asynchronously when the manage screen
		// loads; if it never arrived (open form before load), fall back
		// to a one-rule scratch policy so the form still functions.
		var p *hooks.Policy
		if m.policySnapshot != nil {
			p = m.policySnapshot.Clone()
		} else {
			p = &hooks.Policy{}
		}
		if m.editing != "" && draft.ID != m.editing {
			p.RemoveByID(m.editing)
		}
		_ = p.Add(draft)
		cli := "claude"
		if len(draft.Targets) > 0 {
			cli = draft.Targets[0]
		}
		tr := p.ExplainFor(cli, hooks.ContractOf(m.registry, cli), cmd)
		style := t.Good
		switch tr.Verdict.Decision {
		case hooks.Deny:
			style = t.Err
		case hooks.Ask:
			style = t.Warn
		}
		f.preview = t.Faint.Render("would ") + style.Render(tr.Summary())
	}
	return f
}

// policyRuleFrom reads a rule out of the policy form.
func policyRuleFrom(f *form) (hooks.Rule, error) {
	patterns := splitPatterns(f.Value(2))
	if len(f.keepMatch) > 0 && f.Value(2) == strings.Join(f.keepMatch, " ; ") {
		patterns = f.keepMatch
	}
	if len(patterns) == 0 {
		return hooks.Rule{}, fmt.Errorf("a rule needs at least one pattern")
	}
	matchType := f.Value(3)
	if matchType == "glob" {
		matchType = "" // glob is the default; storing it would be noise
	}
	var targets []string
	if v := f.Value(5); v != "" {
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				targets = append(targets, t)
			}
		}
	}
	r := hooks.Rule{
		ID:        f.Value(0),
		Decision:  hooks.Decision(f.Value(1)),
		Match:     patterns,
		MatchType: matchType,
		Message:   f.Value(4),
		Targets:   targets,
	}
	return r, r.Validate()
}

// splitPatterns splits the patterns field on semicolons. A pattern contains
// spaces — "rm -rf *" is one glob — so whitespace is not a separator here.
func splitPatterns(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type submittedForm struct {
	f       *form
	kind    manageTab
	editing string
	args    []string
	seq     int
}

// submitForm writes whatever the open form describes, its result stamped with
// this submit so a slower earlier save cannot reopen a later form.
func (m *manageScreen) submitForm() tea.Cmd {
	m.submitSeq++
	seq := m.submitSeq
	save := m.saveForm()
	return m.bg.track(func() tea.Msg {
		msg := save()
		if mm, ok := msg.(manageMutatedMsg); ok {
			mm.seq = seq
			return mm
		}
		return msg
	})
}

func (m *manageScreen) saveForm() tea.Cmd {
	f := m.form
	kind, editing := m.formKind, m.editing
	m.inFlight = &submittedForm{f: f, kind: kind, editing: editing, args: m.editingArgs, seq: m.submitSeq}
	m.form = nil
	switch kind {
	case tabMCP:
		return saveMCPCmd(f, editing, m.editingArgs)
	case tabSkills:
		return createSkillCmd(f.Value(0), f.Value(1))
	case tabHooks:
		rule, err := policyRuleFrom(f)
		if err != nil {
			return func() tea.Msg { return manageMutatedMsg{err: err} }
		}
		return savePolicyCmd(rule, editing)
	case tabMemory:
		return createMemoryCmd(f.Value(0), f.Value(1), f.Value(2))
	}
	return func() tea.Msg { return nil }
}

func saveMCPCmd(f *form, editing string, origArgs []string) tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		name := editing
		vals := f.Values()
		offset := 0
		if editing == "" {
			name, offset = vals[0], 1
		}
		args, err := store.SplitArgs(vals[offset+1])
		if err != nil {
			return manageMutatedMsg{err: err}
		}
		// Untouched args stay verbatim: a quote inside one cannot survive the text round trip.
		if editing != "" && vals[offset+1] == store.JoinArgs(origArgs) {
			args = origArgs
		}
		env, err := store.ParseEnvNames(vals[offset+3])
		if err != nil {
			return manageMutatedMsg{err: err}
		}
		def := store.MCPDef{
			Command: vals[offset], Args: args,
			URL: vals[offset+2], Env: env,
		}
		if err := l.EditMCPDefs(context.Background(), func(d *store.MCPDefs) error {
			if _, exists := d.Get(name); editing == "" && exists {
				return fmt.Errorf("mcp server %q already exists", name)
			}
			return d.Set(name, def)
		}); err != nil {
			return manageMutatedMsg{err: err}
		}
		return manageMutatedMsg{what: "mcp " + name}
	}
}

func createSkillCmd(name, description string) tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		var path string
		err := l.Locked(context.Background(), func() (err error) {
			path, err = l.CreateSkill(name, description)
			return err
		})
		if err != nil {
			return manageMutatedMsg{err: err}
		}
		return manageMutatedMsg{what: "skill " + name + " → " + path}
	}
}

func createMemoryCmd(name, topicType, desc string) tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		var path string
		err := l.Locked(context.Background(), func() (err error) {
			path, err = l.NewMemory(name, topicType, desc)
			return err
		})
		if err != nil {
			return manageMutatedMsg{err: err}
		}
		return manageMutatedMsg{what: "memory " + strings.TrimSuffix(filepath.Base(path), ".md") + " → " + path}
	}
}

func savePolicyCmd(rule hooks.Rule, editing string) tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		err := l.Locked(context.Background(), func() error {
			p, err := hooks.Load(l.HookPolicyPath())
			if err != nil {
				return err
			}
			renamed := editing != "" && editing != rule.ID
			if _, clash := p.ByID(rule.ID); (editing == "" || renamed) && clash {
				return fmt.Errorf("rule %q already exists", rule.ID)
			}
			if err := p.Add(rule); err != nil {
				return err
			}
			if renamed {
				p.RemoveByID(editing)
			}
			return l.SaveHookPolicy(p)
		})
		if err != nil {
			return manageMutatedMsg{err: err}
		}
		return manageMutatedMsg{what: "rule " + rule.ID}
	}
}

// confirmedItem re-finds the item the remove prompt was opened on.
func (m *manageScreen) confirmedItem() (manageItem, bool) {
	for _, it := range m.items[m.tab] {
		if it.name == m.confirmName {
			return it, true
		}
	}
	return manageItem{}, false
}

// removeCmd removes it. Skills are moved into backups rather than deleted —
// the same rule that makes trashing a transcript recoverable.
func (m *manageScreen) removeCmd(it manageItem) tea.Cmd {
	name, tab := it.name, m.tab
	return m.bg.track(func() tea.Msg {
		l := store.Default()
		switch tab {
		case tabMCP:
			if err := l.EditMCPDefs(context.Background(), func(d *store.MCPDefs) error {
				if !d.Remove(name) {
					return fmt.Errorf("%q is not a swrm-owned server", name)
				}
				return nil
			}); err != nil {
				return manageMutatedMsg{err: err}
			}
			return manageMutatedMsg{what: "removed mcp " + name}
		case tabSkills:
			var dest string
			err := l.Locked(context.Background(), func() (err error) {
				dest, err = l.RemoveSkill(name)
				return err
			})
			if err != nil {
				return manageMutatedMsg{err: err}
			}
			return manageMutatedMsg{what: "moved skill " + name + " → " + dest}
		case tabHooks:
			err := l.Locked(context.Background(), func() error {
				p, err := hooks.Load(l.HookPolicyPath())
				if err != nil {
					return err
				}
				if !p.RemoveByID(name) {
					return fmt.Errorf("no rule %q", name)
				}
				return l.SaveHookPolicy(p)
			})
			if err != nil {
				return manageMutatedMsg{err: err}
			}
			return manageMutatedMsg{what: "removed rule " + name}
		}
		return manageMutatedMsg{err: fmt.Errorf("nothing to remove on the %s tab", tab)}
	})
}

type editorFinishedMsg struct {
	err error
}

// openEditorCmd builds the editor command when it runs: exec.Command looks the
// binary up on PATH, which is disk I/O and must stay out of Update.
func openEditorCmd(path string) tea.Cmd {
	return func() tea.Msg {
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if strings.TrimSpace(editor) == "" {
			editor = "nano"
		}
		parts := strings.Fields(editor)
		c := exec.Command(parts[0], append(parts[1:], path)...)
		return tea.ExecProcess(c, func(err error) tea.Msg {
			return editorFinishedMsg{err: err}
		})()
	}
}

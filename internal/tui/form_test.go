// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// What is typed must stay on screen, in a form and in the export picker alike.
func TestALongValueScrollsWithItsCursor(t *testing.T) {
	m := newTestManage(t)
	m.Update(tea.WindowSizeMsg{Width: narrowWidth, Height: testHeight})
	long := strings.Repeat("a", 300) + "END"
	m.buildMcpEditForm("x", store.MCPDef{Command: long})
	s := newTestSessions(t)
	s.Update(tea.WindowSizeMsg{Width: narrowWidth, Height: testHeight})
	s.workDir = "/" + long
	s.startExportPicker(fixtureSessions()[0], 0)
	s.updateExportPicker(keyMsg("/"))
	for _, width := range []int{narrowWidth, 60, wideWidth} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: testHeight})
		s.Update(tea.WindowSizeMsg{Width: width, Height: testHeight})
		for name, view := range map[string]string{"form": m.View(frameOf(width)), "picker": s.View(frameOf(width))} {
			line := ""
			for _, l := range strings.Split(ansi.Strip(view), "\n") {
				if strings.Contains(l, "aEND") {
					line = l
				}
			}
			if line == "" || ansi.StringWidth(line) > width {
				t.Errorf("%s at %d columns: the end of the value is off screen, line %q", name, width, line)
			}
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyHome})
	m.Update(tea.WindowSizeMsg{Width: narrowWidth, Height: testHeight})
	if v := ansi.Strip(m.View(frameOf(narrowWidth))); strings.Contains(v, "aEND") {
		t.Error("a resize scrolled away from the cursor")
	}
}

// A text input holds no newline or tab, so an untouched field differs from what
// was stored; saving must not take that for an edit.
func TestAnUntouchedFieldKeepsItsNewlinesAndTabs(t *testing.T) {
	m := newTestManage(t)
	l := store.Default()
	def := store.MCPDef{Command: "sh", Args: []string{"-c", "cd /tmp\n\texec server", "a\nb"}}
	if err := l.EditMCPDefs(t.Context(), func(d *store.MCPDefs) error { return d.Set("wrapped", def) }); err != nil {
		t.Fatal(err)
	}
	m.buildMcpEditForm("wrapped", def)
	m.form.fields[3].input.SetValue("SOME_TOKEN")
	if msg := m.submitForm()().(manageMutatedMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	defs, _ := l.LoadMCPDefs()
	if got := defs.Servers["wrapped"]; !slices.Equal(got.Args, def.Args) || !slices.Equal(got.Env, []string{"SOME_TOKEN"}) {
		t.Errorf("an env-only edit saved %+v, want args %q", got, def.Args)
	}

	rule := hooks.Rule{ID: "r", Decision: hooks.Deny, Match: []string{"cat <<EOF\n*", "git push "}}
	got, err := policyRuleFrom(m.newPolicyForm(rule))
	if err != nil || !slices.Equal(got.Match, rule.Match) {
		t.Errorf("an untouched rule saves the patterns %q (%v), want %q", got.Match, err, rule.Match)
	}
}

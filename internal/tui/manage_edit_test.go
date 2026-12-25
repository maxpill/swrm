// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"

	tea "github.com/charmbracelet/bubbletea"
)

// Pressing 'e' returns only a tea.Cmd: the form is built when that Cmd's
// message lands in Update, so the disk read never runs in the key handler.
func TestEditFormLoadIsAsync(t *testing.T) {
	m := newTestManage(t)
	// newTestManage already sets SWRM_HOME; resolve the resulting home
	// and seed the policy under it so loadManageCmd sees it.
	home := configHomeForTest(t)
	hooksDir := filepath.Join(home, "store", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	policy := `[[rule]]
id = "no-rm-rf"
match = ["rm *"]
decision = "deny"
message = "no"
`
	if err := os.WriteFile(filepath.Join(hooksDir, "policy.toml"), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	m.tab = tabHooks
	msg := loadManageCmd()()
	if loadedMsg, ok := msg.(manageLoadedMsg); ok && loadedMsg.err != nil {
		t.Fatalf("load err: %v", loadedMsg.err)
	}
	m.Update(msg)

	if len(m.items[tabHooks]) == 0 {
		t.Fatalf("expected rules loaded, got %d items; m.err=%q", len(m.items[tabHooks]), m.err)
	}
	m.cursor = 0

	// 'e' must produce a tea.Cmd, not a form attached to the screen.
	_, cmd := m.Update(keyMsg("e"))
	if cmd == nil {
		t.Fatal("'e' returned no tea.Cmd — async load broken")
	}
	if m.form != nil {
		t.Fatal("form attached synchronously — disk I/O must run via Cmd")
	}

	// Drive the cmd; it returns a typed message that Update handles
	// without further I/O.
	result := cmd()
	switch result.(type) {
	case editMCPFormMsg, editPolicyFormMsg, editFormFailedMsg:
		// expected
	default:
		t.Fatalf("unexpected cmd message type %T", result)
	}
}

// configHomeForTest returns the SWRM_HOME the test helper just installed,
// so the policy file can be written where the loader will find it.
func configHomeForTest(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SWRM_HOME", home)
	return home
}

// silence unused-import warning when the test's assertions compile
// out under future refactors.
var _ tea.Msg = (tea.Msg)(nil)

func TestCreatingAPolicyRefusesAnExistingID(t *testing.T) {
	hermeticHome(t)
	l := store.Default()
	_ = l.Init()
	first := hooks.Rule{ID: "dup", Match: []string{"rm *"}, Decision: hooks.Deny}
	if msg := savePolicyCmd(first, "")().(manageMutatedMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	second := hooks.Rule{ID: "dup", Match: []string{"git push*"}, Decision: hooks.Ask}
	msg := savePolicyCmd(second, "")().(manageMutatedMsg)
	if msg.err == nil || !strings.Contains(msg.err.Error(), "already exists") {
		t.Fatalf("create over an existing id: err = %v", msg.err)
	}
	p, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := p.ByID("dup"); r.Decision != hooks.Deny {
		t.Errorf("the existing rule was replaced: %+v", r)
	}
}

func TestSaveMCPRefusesExistingName(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t0 := NewTheme()
	f := newForm(t0, "new",
		textField(t0, "name", "", "dup", true, nil),
		textField(t0, "command", "", "cmd", true, nil),
		textField(t0, "args", "", "", false, nil),
		textField(t0, "url", "", "", false, nil),
		textField(t0, "env", "", "", false, nil),
	)
	first := saveMCPCmd(f, "", nil)().(manageMutatedMsg)
	if first.err != nil {
		t.Fatal(first.err)
	}
	second := saveMCPCmd(f, "", nil)().(manageMutatedMsg)
	if second.err == nil || !strings.Contains(second.err.Error(), "already exists") {
		t.Fatalf("second add err = %v", second.err)
	}
}

// exec.Command looks the editor up on PATH, which is disk I/O: the command is
// built when the Cmd runs, not in Update.
func TestOpenEditorLooksTheEditorUpOffTheEventLoop(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("VISUAL", "late-editor")
	cmd := openEditorCmd("/tmp/x.md")
	editor := filepath.Join(bin, "late-editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	msg := cmd()
	c := reflect.ValueOf(msg).FieldByName("cmd").Elem().Elem().Field(0).Elem()
	if got := c.FieldByName("Path").String(); got != editor {
		t.Errorf("editor resolved to %q when openEditorCmd was called, want %q when it ran", got, editor)
	}
}

func mcpForm(th *Theme, name, env string) *form {
	return newForm(th, "new",
		textField(th, "name", "", name, true, nil),
		textField(th, "command", "", "cmd", true, nil),
		textField(th, "args", "", "", false, nil),
		textField(th, "url", "", "", false, nil),
		textField(th, "env", "", env, false, nil),
	)
}

// Two saves in flight: the first one's failure must not reopen the second
// form with the first one's error, and the second one's failure still
// reopens its own form.
func TestFailedSaveReopensOnlyItsOwnForm(t *testing.T) {
	m := newTestManage(t)
	m.form, m.formKind = mcpForm(m.t, "first", "A=1"), tabMCP
	first := m.submitForm()
	m.form, m.formKind = mcpForm(m.t, "second", "B=2"), tabMCP
	second := m.submitForm()
	m.Update(first())
	if m.form != nil {
		t.Fatalf("the first save's failure reopened %q", m.form.Value(0))
	}
	m.Update(second())
	if m.form == nil || m.form.Value(0) != "second" {
		t.Fatal("the second save's failure did not reopen its form")
	}
}

func TestRenamingAPolicyRemovesTheOldRule(t *testing.T) {
	hermeticHome(t)
	l := store.Default()
	_ = l.Init()
	mk := func(id string) hooks.Rule {
		return hooks.Rule{ID: id, Match: []string{"rm *"}, Decision: hooks.Deny}
	}
	if msg := savePolicyCmd(mk("old"), "")().(manageMutatedMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	if msg := savePolicyCmd(mk("new"), "old")().(manageMutatedMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	p, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.ByID("old"); ok {
		t.Error("the pre-rename rule survived")
	}
	if _, ok := p.ByID("new"); !ok {
		t.Error("the renamed rule is missing")
	}
}

func TestPolicyFormKeepsStoredPatternWithSemicolon(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.form = m.newPolicyForm(hooks.Rule{
		ID: "pipe", Decision: hooks.Deny, MatchType: "regex", Message: "old",
		Match: []string{`curl .*\| *sh;?`},
	})
	m.form.fields[4].input.SetValue("new")
	rule, err := policyRuleFrom(m.form)
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.Match) != 1 || rule.Match[0] != `curl .*\| *sh;?` || rule.Message != "new" {
		t.Errorf("rule = %+v, want the pattern verbatim", rule)
	}
}

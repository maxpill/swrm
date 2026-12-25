// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

func newTestManage(t *testing.T) *manageScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabSkills
	return m
}

// Adoption is offered, never performed on its own, so the affordance has to
// appear exactly when there is something to adopt.
func TestManageOffersAdoptOnlyWhenSomethingIsPending(t *testing.T) {
	m := newTestManage(t)
	if hasKey(m.Keys(), "a") {
		t.Error("adopt offered with nothing pending")
	}

	m.Update(syncDoneMsg{
		lines: []string{"already in sync"},
		pending: []store.Adoptable{
			{Kind: "mcp", CLI: "claude", Name: "tavily"},
			{Kind: "skill", CLI: "codex", Name: "their-skill"},
		},
	})
	if !hasKey(m.Keys(), "a") {
		t.Error("adopt not offered despite pending items")
	}
	// A sync kicks off a reload of the store; the count shows once it lands.
	m.Update(manageLoadedMsg{gen: m.loadGen})
	if !strings.Contains(m.Status(), "2 to adopt") {
		t.Errorf("status = %q", m.Status())
	}

	view := m.View(frameOf(wideWidth))
	for _, want := range []string{"tavily", "their-skill", "press a to adopt"} {
		if !strings.Contains(view, want) {
			t.Errorf("view is missing %q:\n%s", want, view)
		}
	}
}

// The on-launch sync runs before Manage is ever opened, so its result has to
// reach the screen while another one is active.
func TestBackgroundSyncReachesManageBeforeItIsOpened(t *testing.T) {
	r := newTestRoot(t)
	if r.active == ScreenManage {
		t.Fatal("this test needs to start somewhere else")
	}
	r.Update(autoSyncDoneMsg{report: store.SyncReport{
		Lines:   []string{"claude       skill  x   linked"},
		Pending: []store.Adoptable{{Kind: "mcp", CLI: "claude", Name: "tavily"}},
	}})

	m := r.screens[ScreenManage].(*manageScreen)
	if len(m.pending) != 1 {
		t.Fatalf("manage has %d pending items, want the one the sync found", len(m.pending))
	}
	if r.active == ScreenManage {
		t.Error("a background sync switched screens")
	}
}

// The switch is what makes on-launch sync opt-out, so it has to survive the
// round trip through the manifest.
func TestAutoSyncToggleWritesTheManifest(t *testing.T) {
	m := newTestManage(t)
	m.Update(manageLoadedMsg{autoSync: true})
	if !m.autoSync {
		t.Fatal("loaded state ignored")
	}
	if !strings.Contains(m.Status(), "sync on launch") {
		t.Errorf("status does not show the switch: %q", m.Status())
	}

	cmd := setAutoSyncCmd(false)
	got, ok := cmd().(syncAutoMsg)
	if !ok || got.err != nil || got.on {
		t.Fatalf("setAutoSyncCmd(false) = %#v", got)
	}
	m.Update(got)
	if m.autoSync {
		t.Error("screen still reports the switch as on")
	}

	man, err := store.LoadManifest(store.Default().ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	if man.Sync.AutoEnabled() {
		t.Error("the manifest still has sync on launch enabled")
	}
}

func hasKey(bindings []key.Binding, k string) bool {
	for _, b := range bindings {
		for _, key := range b.Keys() {
			if key == k {
				return true
			}
		}
	}
	return false
}

// With a form open, q types into the field instead of quitting the program.
func TestManageCapturesKeysWhileAFormIsOpen(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabMCP
	if m.Capturing() {
		t.Fatal("Capturing() is true with no form open")
	}
	m.openNewForm()
	if !m.Capturing() {
		t.Fatal("Capturing() is false while a form has focus — q would quit mid-typing")
	}
	m.Update(keyMsg("q"))
	if got := m.form.Value(0); got != "q" {
		t.Errorf("first field = %q, want the keystroke to reach it", got)
	}
}

// tab is the root's key. A form must not bind it, or the screen and the root
// fight over what tab means.
func TestFormLeavesTabAlone(t *testing.T) {
	th := NewTheme()
	f := newForm(th, "t",
		textField(th, "one", "", "", false, nil),
		textField(th, "two", "", "", false, nil))
	before := f.focus
	f.Update(keyMsg("tab"))
	if f.focus != before {
		t.Errorf("tab moved the focus %d → %d; ↑/↓ are the field keys", before, f.focus)
	}
}

func TestFormNavigatesAndSubmits(t *testing.T) {
	th := NewTheme()
	f := newForm(th, "t",
		textField(th, "one", "", "", true, nil),
		textField(th, "two", "", "", false, nil))

	// enter advances rather than submitting until the last field.
	f.fields[0].input.SetValue("x")
	submitted, _, _ := f.Update(keyMsg("enter"))
	if submitted {
		t.Error("enter submitted from a non-final field")
	}
	if f.focus != 1 {
		t.Errorf("focus = %d, want 1", f.focus)
	}
	submitted, _, _ = f.Update(keyMsg("enter"))
	if !submitted {
		t.Error("enter on the last field did not submit")
	}

	// ctrl+s submits from anywhere.
	f.focusField(0)
	if submitted, _, _ := f.Update(keyMsg("ctrl+s")); !submitted {
		t.Error("ctrl+s did not submit")
	}
	// esc cancels.
	if _, cancelled, _ := f.Update(keyMsg("esc")); !cancelled {
		t.Error("esc did not cancel")
	}
}

func TestFormValidationBlocksSubmit(t *testing.T) {
	th := NewTheme()
	f := newForm(th, "t", textField(th, "name", "", "", true, nil))
	submitted, _, _ := f.Update(keyMsg("ctrl+s"))
	if submitted {
		t.Error("an empty required field was submitted")
	}
	if f.err == "" {
		t.Error("no error was shown for the empty required field")
	}
	// And a field-level validator refuses bad input with its own message.
	f2 := newForm(th, "t", textField(th, "name", "", "Bad Name", true, func(v string) error {
		if !strings.HasPrefix(v, "ok") {
			return errBadName
		}
		return nil
	}))
	if submitted, _, _ := f2.Update(keyMsg("ctrl+s")); submitted {
		t.Error("a value the validator rejects was submitted")
	}
	if !strings.Contains(f2.err, "bad name") {
		t.Errorf("err = %q, want the validator's message", f2.err)
	}
}

func TestFormChoiceFieldCyclesOnSpace(t *testing.T) {
	th := NewTheme()
	f := newForm(th, "t", choiceField("decision", []string{"deny", "ask", "allow"}, 0))
	if got := f.Value(0); got != "deny" {
		t.Fatalf("initial = %q", got)
	}
	f.Update(keyMsg(" "))
	if got := f.Value(0); got != "ask" {
		t.Errorf("after space = %q, want ask", got)
	}
	f.Update(keyMsg(" "))
	f.Update(keyMsg(" "))
	if got := f.Value(0); got != "deny" {
		t.Errorf("after three spaces = %q, want it wrapped to deny", got)
	}
}

// The policy form evaluates the rule being written against a test command, so a
// guard rule is verified before it is saved rather than the next time someone
// runs the command it was meant to stop.
func TestPolicyFormPreviewsTheVerdict(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabHooks
	m.openNewForm()
	f := m.form

	f.fields[0].input.SetValue("no-rm-rf")
	f.fields[2].input.SetValue("rm -rf *")
	f.fields[6].input.SetValue("rm -rf /tmp/x")
	f.onChange(f)

	got := ansi.Strip(f.preview)
	if !strings.Contains(got, "deny") || !strings.Contains(got, "no-rm-rf") {
		t.Errorf("preview = %q, want it to show the deny verdict and the rule id", got)
	}

	// A command the rule does not cover must read as allowed.
	f.fields[6].input.SetValue("ls -la")
	f.onChange(f)
	if got := ansi.Strip(f.preview); !strings.Contains(got, "allow") {
		t.Errorf("preview = %q, want allow for an unmatched command", got)
	}
}

// Each empty tab names the key that creates its items, since the screen can create them itself.
func TestEmptyTabsPointAtTheKeyThatCreates(t *testing.T) {
	for _, tab := range []manageTab{tabSkills, tabMCP, tabHooks, tabMemory} {
		if hint := tab.emptyHint(); !strings.Contains(hint, "press n") {
			t.Errorf("%s hint = %q, want it to mention n", tab, hint)
		}
	}
}

var errBadName = errBadNameType{}

type errBadNameType struct{}

func (errBadNameType) Error() string { return "bad name" }

// A spaced glob such as "rm -rf *" stays one pattern, since a bare "*" from splitting would match every command.
func TestPolicyFormTreatsASpacedGlobAsOnePattern(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabHooks
	m.openNewForm()
	f := m.form
	f.fields[0].input.SetValue("no-rm-rf")
	f.fields[2].input.SetValue("rm -rf *")

	rule, err := policyRuleFrom(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.Match) != 1 || rule.Match[0] != "rm -rf *" {
		t.Fatalf("patterns = %q, want one pattern \"rm -rf *\"", rule.Match)
	}

	// And the rule must not swallow unrelated commands.
	p := &hooks.Policy{}
	if err := p.Add(rule); err != nil {
		t.Fatal(err)
	}
	if got := p.Evaluate("claude", "ls -la").Decision; got != hooks.Allow {
		t.Errorf("`ls -la` evaluated as %v — the rule matches far too much", got)
	}
	if got := p.Evaluate("claude", "rm -rf /tmp/x").Decision; got != hooks.Deny {
		t.Errorf("`rm -rf /tmp/x` evaluated as %v, want deny", got)
	}
}

// Several patterns are separated with semicolons, and survive a round trip
// through the form.
func TestPolicyFormRoundTripsSeveralPatterns(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabHooks
	m.form = m.newPolicyForm(hooks.Rule{
		ID: "multi", Decision: hooks.Deny, Match: []string{"rm -rf *", "rm -fr *"},
	})
	rule, err := policyRuleFrom(m.form)
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.Match) != 2 || rule.Match[0] != "rm -rf *" || rule.Match[1] != "rm -fr *" {
		t.Errorf("patterns = %q, want both preserved", rule.Match)
	}
}

// The footer truncates, so the sync key must come before n/e/d or it is cut off.
func TestSyncKeyComesBeforeTheAuthoringKeys(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	for _, tab := range []manageTab{tabSkills, tabMCP, tabHooks, tabMemory} {
		m.tab = tab
		syncAt, newAt := -1, -1
		for i, b := range m.Keys() {
			switch b.Help().Desc {
			case "sync all CLIs":
				syncAt = i
			case "new":
				newAt = i
			}
		}
		if syncAt < 0 {
			t.Errorf("%s: the sync key is missing from the footer entirely", tab)
			continue
		}
		if newAt >= 0 && syncAt > newAt {
			t.Errorf("%s: sync is at %d, after new at %d — it gets truncated away", tab, syncAt, newAt)
		}
	}
}

func TestBrokenPolicyIsReportedNotShownAsEmpty(t *testing.T) {
	m := newTestManage(t)
	hooksDir := filepath.Join(configHomeForTest(t), "store", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "policy.toml"), []byte("[[rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.Update(loadManageCmd()())
	if !strings.Contains(m.Status(), "policy.toml") {
		t.Errorf("status %q does not mention the unreadable policy", m.Status())
	}
}

// Mutations and syncs each reload the store; an older load
// that lands last must not replace the newer list.
func TestManageDropsAStaleStoreLoad(t *testing.T) {
	m := newTestManage(t)
	older := m.load(func() tea.Msg { return manageLoadedMsg{items: [manageTabCount][]manageItem{{{name: "old"}}}} })
	newer := m.load(func() tea.Msg { return manageLoadedMsg{items: [manageTabCount][]manageItem{{{name: "new"}}}} })
	m.Update(newer())
	m.Update(older())
	if got := m.items[0]; len(got) != 1 || got[0].name != "new" {
		t.Errorf("items = %+v, want the newer load", got)
	}
}

func TestBackgroundSyncErrorsAndNotesReachManage(t *testing.T) {
	r := newTestRoot(t)
	r.Update(autoSyncDoneMsg{report: store.SyncReport{
		Notes: []string{"claude       2 skipped-foreign"},
		Errs:  []error{errors.New("codex mcp: boom")},
	}})
	if r.syncState != syncErrored {
		t.Errorf("syncState = %v, want errored", r.syncState)
	}
	m := r.screens[ScreenManage].(*manageScreen)
	log := strings.Join(m.syncLog, "\n")
	for _, want := range []string{"2 skipped-foreign", "! codex mcp: boom"} {
		if !strings.Contains(log, want) {
			t.Errorf("manage sync log is missing %q:\n%s", want, log)
		}
	}
}

func TestAutoSyncManifestErrorShowsSyncOff(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	l := store.Default()
	if err := os.MkdirAll(filepath.Dir(l.ManifestPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.ManifestPath(), []byte("not = [valid"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, ok := autoSyncCmd(adapter.Registry{}, &bgSync{})().(autoSyncDoneMsg)
	if !ok || !msg.off || msg.err == nil || !strings.Contains(msg.err.Error(), "sync off: manifest:") {
		t.Fatalf("autoSyncCmd = %#v", msg)
	}
	r := newTestRoot(t)
	r.Update(msg)
	if g := r.syncGlyph(); !strings.Contains(g, "sync off: manifest:") {
		t.Errorf("glyph = %q", g)
	}
}

// An MCP definition that loads after the user moved to another tab is still an
// MCP form, and never replaces a form they already opened.
func TestEditFormLoadedLateKeepsItsKind(t *testing.T) {
	m := newTestManage(t)
	m.tab = tabMemory
	m.Update(editMCPFormMsg{name: "tavily", def: store.MCPDef{Command: "npx"}})
	if m.form == nil || m.formKind != tabMCP {
		t.Fatalf("form %v kind %v, want an MCP form", m.form != nil, m.formKind)
	}
	m.Update(editMCPFormMsg{name: "other", def: store.MCPDef{Command: "x"}})
	if m.editing != "tavily" {
		t.Errorf("a late load replaced the open form with %q", m.editing)
	}
}

// Manage keeps what a sync applied from the Sync screen left unadopted.
func TestAppliedSyncKeepsUnadoptedPending(t *testing.T) {
	m := newTestManage(t)
	keep := store.Adoptable{Kind: "mcp", CLI: "codex", Name: "keep"}
	m.pending = []store.Adoptable{keep, {Kind: "skill", CLI: "claude", Name: "took"}}
	m.Update(syncDoneMsg{applied: true, pending: []store.Adoptable{keep}})
	if len(m.pending) != 1 || m.pending[0].Name != "keep" {
		t.Errorf("pending = %v, want only keep", m.pending)
	}
}

// A destructive confirm must name what it is about to remove.
func TestRemoveConfirmNamesTheItem(t *testing.T) {
	m := newTestManage(t)
	m.tab = tabMCP
	m.items[tabMCP] = []manageItem{{name: "tavily"}}
	m.Update(keyMsg("d"))
	if !m.confirmRemove || !strings.Contains(ansi.Strip(m.Status()), "remove tavily") {
		t.Errorf("confirm %v, status %q", m.confirmRemove, ansi.Strip(m.Status()))
	}
}

// A toggle or an $EDITOR save is only real once it is materialized.
func TestManageToggleAndEditorSaveStartASync(t *testing.T) {
	m := newTestManage(t)
	m.tab = tabSkills
	m.items[tabSkills] = []manageItem{{name: "s"}}
	m.Update(keyMsg(" "))
	if !m.syncing {
		t.Error("space did not start a sync")
	}
	m.syncing = false
	m.Update(editorFinishedMsg{})
	if !m.syncing {
		t.Error("a file saved in $EDITOR did not start a sync")
	}
}

func TestManageSyncFooterCountsInsteadOfEchoingTheLastLine(t *testing.T) {
	m := newTestManage(t)
	m.Update(syncDoneMsg{lines: []string{"wrote a", "wrote b", "note: standing", "! codex: boom"}, changes: 2, notes: 1})
	foot := ansi.Strip(strings.Join(m.syncFooter(NewTheme(), 80), "\n"))
	if foot != "2 changes · 1 note\n! codex: boom" {
		t.Errorf("footer = %q", foot)
	}
}

// A rule aimed at one CLI is previewed as that CLI, not as Claude.
func TestPolicyPreviewUsesTheRulesFirstTarget(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newManageScreen(NewTheme())
	m.tab = tabHooks
	f := m.newPolicyForm(hooks.Rule{
		ID: "halt", Decision: hooks.Deny, Match: []string{"reboot*"}, Targets: []string{"codex"},
	})
	f.fields[6].input.SetValue("reboot now")
	f.onChange(f)
	if !strings.Contains(f.preview, "deny") {
		t.Errorf("preview = %q, want a deny for the rule's own CLI", f.preview)
	}
}

// Manage's sync keys still work on the clis tab, so their results show in its status line.
func TestManageNotesSyncResultsOnTheCLIsTab(t *testing.T) {
	m := newTestManage(t)
	m.tab = tabCLIs
	m.Update(syncAutoMsg{on: true})
	if got := m.Status(); !strings.Contains(got, "sync on launch on") {
		t.Errorf("status = %q", got)
	}
	m.Update(syncAutoMsg{on: false})
	if got := m.Status(); !strings.Contains(got, "sync on launch off") {
		t.Errorf("status = %q", got)
	}
	m.Update(syncDoneMsg{lines: []string{"wrote a", "wrote b"}, changes: 2})
	if got := m.Status(); !strings.Contains(got, "synced · 2 changes") {
		t.Errorf("status = %q", got)
	}
}

func TestAManageReloadKeepsTheCursorOnItsItem(t *testing.T) {
	m := newTestManage(t)
	items := func(names ...string) manageLoadedMsg {
		msg := manageLoadedMsg{gen: m.loadGen}
		for _, n := range names {
			msg.items[tabSkills] = append(msg.items[tabSkills], manageItem{name: n})
		}
		return msg
	}
	m.Update(items("b", "c"))
	m.Update(keyMsg("j"))
	m.Update(items("a", "b", "c"))
	if got := m.items[tabSkills][m.cursor].name; got != "c" {
		t.Errorf("the cursor is on %q after a reload, want c", got)
	}
	m.Update(items("a"))
	if m.cursor != 0 {
		t.Errorf("cursor = %d in a one-item list", m.cursor)
	}
}

func TestManageConfirmRemoveActsOnThePromptedItem(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newTestManage(t)
	m.tab = tabSkills
	m.items[tabSkills] = []manageItem{{name: "alpha"}, {name: "beta"}}
	m.cursor = 0
	m.Update(keyMsg("d"))
	if !m.confirmRemove {
		t.Fatal("no confirm prompt")
	}
	// A reload lands and re-sorts, then alpha vanishes: the cursor row is
	// now beta, which must not be removed.
	m.items[tabSkills] = []manageItem{{name: "beta"}}
	m.cursor = 0
	_, cmd := m.Update(keyMsg("y"))
	if cmd != nil {
		t.Error("removal ran against a different item after the prompted one vanished")
	}
	if !strings.Contains(m.note, "no longer") {
		t.Errorf("note = %q, want a message that the item is gone", m.note)
	}
}

func TestManageConfirmRemoveFollowsTheItemWhenRowsMove(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newTestManage(t)
	m.tab = tabSkills
	m.items[tabSkills] = []manageItem{{name: "alpha"}, {name: "beta"}}
	m.cursor = 0
	m.Update(keyMsg("d"))
	m.items[tabSkills] = []manageItem{{name: "beta"}, {name: "alpha"}}
	it, ok := m.confirmedItem()
	if !ok || it.name != "alpha" {
		t.Errorf("confirmedItem = %+v, %v; want alpha", it, ok)
	}
}

func TestManageStatusShowsNote(t *testing.T) {
	m := newTestManage(t)
	m.note = "mcp foo"
	if !strings.Contains(m.Status(), "mcp foo") {
		t.Errorf("status = %q", m.Status())
	}
}

func TestSkillsTabDoesNotAdvertiseEdit(t *testing.T) {
	hermeticHome(t)
	m := newManageScreen(NewTheme())
	m.tab = tabSkills
	for _, k := range m.Keys() {
		if k.Help().Key == "e" {
			t.Error("e is advertised on the skills tab")
		}
	}
}

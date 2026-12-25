// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
	"github.com/maxpill/swrm/internal/syncer"
)

type manageTab int

const (
	// tabCLIs is the CLIs and their profiles, a screen of its own (clisScreen)
	// that the tab hands everything to.
	tabCLIs manageTab = iota
	tabSkills
	tabMCP
	tabHooks
	tabMemory
	tabCommands
	tabAgents
	tabPlugins
	manageTabCount
)

func (t manageTab) String() string {
	return [...]string{"clis", "skills", "mcp", "hooks", "memory", "commands", "agents", "plugins"}[t]
}

// toggleable reports whether a tab's items can be enabled/disabled — hooks
// and memory have no per-item switch.
func (t manageTab) toggleable() bool {
	return t == tabSkills || t == tabMCP || t == tabCommands || t == tabAgents || t == tabPlugins
}

// authorable reports whether a tab's contents can be created and removed from
// here. Commands and agents are edited as files and removed with
// `swrm command|agent remove`; plugins belong to the CLI that installed them.
func (t manageTab) authorable() bool { return t > tabCLIs && t < tabCommands }

// editsFile reports whether e/enter opens the selected item's file.
func (t manageTab) editsFile() bool { return t == tabMemory || t == tabCommands || t == tabAgents }

// emptyHint says what to do about an empty tab.
func (t manageTab) emptyHint() string {
	switch t {
	case tabSkills:
		return "no skills — press n to write one, or `swrm store import` to adopt what a CLI already has"
	case tabMCP:
		return "no MCP servers — press n to define one"
	case tabHooks:
		return "no guard rules — press n to add one"
	case tabMemory:
		return "no memory topics — press n to write one, or run swrm sync to link personal memory"
	case tabCommands:
		return "no slash commands — sync adopts the ones a CLI already has"
	case tabAgents:
		return "no subagents — sync adopts the ones a CLI already has"
	case tabPlugins:
		return "no plugins — sync shares the plugins enabled in Claude Code"
	}
	return "nothing here yet"
}

type manageItem struct {
	name        string
	detail      string
	enabled     bool
	description string
	path        string
	mcpDef      *store.MCPDef
	hookRule    *hooks.Rule
	preview     string // memory topic text, read by the loader so View does no I/O
}

type manageLoadedMsg struct {
	gen            int // the load it answers; an older one landing late is dropped
	items          [manageTabCount][]manageItem
	autoSync       bool
	policySnapshot *hooks.Policy
	err            error
	loadErr        error // a tab that failed to load; the others still show
}

// manageTabMsg opens a tab of Manage from another screen.
type manageTabMsg struct{ tab manageTab }

type manageScreen struct {
	t    *Theme
	tab  manageTab
	clis *clisScreen
	// cliNote is what Manage's own sync keys did, shown on the clis tab's status line.
	cliNote string
	items   [manageTabCount][]manageItem
	cursor  int
	width   int
	loading bool
	loadGen int // latest load; mutations, syncs and switches each start one
	syncing bool
	syncGen int
	// unsynced marks edits that wait in the store for the user's own sync.
	unsynced bool
	syncLog  []string
	// syncChanges and syncNotes are the counts of the last report.
	syncChanges, syncNotes int
	// pending is what the CLIs have that the store doesn't. Adopting is a
	// decision, so it is surfaced and waited on rather than done.
	pending  []store.Adoptable
	autoSync bool
	err      string
	note     string
	spin     spinner.Model

	// registry is the adapter set the sync commands run against.
	registry adapter.Registry
	bg       *bgSync

	// form, when non-nil, is an open authoring form. It owns the keyboard while
	// it is up — see form.go for the key contract and why tab is left alone.
	form     *form
	formKind manageTab
	editing  string // "" when creating
	// editingArgs is the edited MCP server's args as stored.
	editingArgs []string
	// inFlight is the submitted form, reopened if its save fails; submitSeq
	// numbers submits so only that save's result can reopen it.
	inFlight  *submittedForm
	submitSeq int
	// confirmRemove guards a removal the same way trashing a session does.
	confirmRemove bool
	// confirmName is the item the prompt was opened on; a reload can move the
	// cursor before y lands.
	confirmName string

	// policySnapshot is the canonical hook policy as it stood the last
	// time the manage screen loaded it. The policy form's live preview
	// evaluates against this snapshot rather than re-reading the file
	// on every keystroke — which would put disk I/O on the Bubble Tea
	// Update path. The snapshot is refreshed whenever the screen loads.
	policySnapshot *hooks.Policy

	keyPrev, keyNext  key.Binding
	keyUp, keyDown    key.Binding
	keyToggle         key.Binding
	keySync, keyLoad  key.Binding
	keyAdopt, keyAuto key.Binding
	keyNew, keyEdit   key.Binding
	keyRemove         key.Binding
	keyOpen           key.Binding
}

func newManageScreen(t *Theme) *manageScreen {
	return &manageScreen{
		t:    t,
		spin: newSpinner(t),
		clis: newCLIsScreen(t),
		// tab belongs to the root (screens); a sub-tab moves with ←/→ here and
		// on every other screen.
		keyPrev:   key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/→", "tabs")),
		keyNext:   key.NewBinding(key.WithKeys("right", "l")),
		keyUp:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "move")),
		keyDown:   key.NewBinding(key.WithKeys("down", "j")),
		keyToggle: key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "enable/disable")),
		keySync:   key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "sync all CLIs")),
		keyLoad:   key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload")),
		keyAdopt:  key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "adopt into store")),
		keyAuto:   key.NewBinding(key.WithKeys("A"), key.WithHelp("A", "sync on launch")),
		keyNew:    key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new")),
		keyEdit:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		keyRemove: key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "remove")),
		keyOpen:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "edit file")),
	}
}

func (m *manageScreen) ID() ScreenID { return ScreenManage }

// Capturing is true while a form has focus, so typing "q" into a field does not quit the program.
// The clis tab captures only while it is open: a question it got in the
// background waits there, and keys go to the tab that is showing.
func (m *manageScreen) Capturing() bool {
	return m.form != nil || m.confirmRemove || m.tab == tabCLIs && m.clis.Capturing()
}

// onCLIs reports the clis tab owning the keyboard, Manage's own modals aside.
func (m *manageScreen) onCLIs() bool { return m.tab == tabCLIs && m.form == nil && !m.confirmRemove }

// manageHints is how many keys the footer holds; help has them all.
const manageHints = 6

func (m *manageScreen) Keys() []key.Binding {
	if m.form != nil {
		return formKeys()
	}
	if m.confirmRemove {
		return []key.Binding{key.NewBinding(key.WithKeys("y"), key.WithHelp("y/n", "confirm remove"))}
	}
	if m.onCLIs() {
		if m.clis.Capturing() {
			return m.clis.Keys()
		}
		keys := append([]key.Binding{m.keyPrev}, m.clis.Keys()...)
		return keys[:min(len(keys), manageHints)]
	}
	keys := []key.Binding{m.keyPrev}
	if len(m.pending) > 0 {
		keys = append(keys, m.keyAdopt)
	}
	if m.tab.toggleable() {
		keys = append(keys, m.keyToggle)
	}
	// Sync comes before the authoring keys: the footer truncates, and syncing is
	// what makes any of this take effect.
	keys = append(keys, m.keySync)
	if m.tab.authorable() {
		keys = append(keys, m.keyNew)
		// Skills and memory are edited as files; the form has nothing to offer for them.
		if m.tab != tabSkills && m.tab != tabMemory {
			keys = append(keys, m.keyEdit)
		}
		if m.tab == tabMemory && len(m.items[m.tab]) > 0 {
			keys = append(keys, key.NewBinding(key.WithKeys("enter", "e"), key.WithHelp("enter/e", "edit topic")))
		}
		if len(m.items[m.tab]) > 0 && m.tab != tabMemory {
			keys = append(keys, m.keyRemove)
		}
	}
	if (m.tab == tabCommands || m.tab == tabAgents) && len(m.items[m.tab]) > 0 {
		keys = append(keys, key.NewBinding(key.WithKeys("enter", "e"), key.WithHelp("enter/e", "edit file")))
	}
	return keys[:min(len(keys), manageHints)]
}

// helpKeys is every key the screen has, whatever tab is open.
func (m *manageScreen) helpKeys() []key.Binding {
	return []key.Binding{
		m.keyUp, m.keyPrev, m.keyToggle, m.keyOpen, m.keySync, m.keyNew, m.keyEdit, m.keyRemove, m.keyAdopt, m.keyAuto, m.keyLoad,
	}
}

// subHelp is the clis tab's keys, which help lists apart from Manage's own.
func (m *manageScreen) subHelp() (string, []key.Binding) { return "manage › clis", m.clis.helpKeys() }

func (m *manageScreen) Status() string {
	if m.onCLIs() && !m.syncing && m.err == "" {
		if c := m.clis; m.cliNote != "" && c.note == "" && c.busy == "" && !c.loading && c.pending == 0 {
			return m.t.Dim.Render(m.cliNote)
		}
		return m.clis.Status()
	}
	switch {
	case m.confirmRemove:
		return m.t.Warn.Render(fmt.Sprintf("remove %s from %s?  [y/n]", m.confirmName, m.tab))
	case m.loading:
		return m.spin.View() + m.t.Dim.Render(" loading store…")
	case m.syncing:
		return m.spin.View() + m.t.Dim.Render(" syncing every CLI…")
	case m.err != "":
		return m.t.Err.Render(m.err)
	}
	note := fmt.Sprintf("%d %s", len(m.items[m.tab]), m.tab)
	if m.autoSync {
		note += " · sync on launch"
	} else {
		note += " · sync on launch off"
	}
	if n := len(m.pending); n > 0 {
		note += fmt.Sprintf(" · %d to adopt", n)
	}
	if m.note != "" {
		note += " · " + m.note
	}
	if m.unsynced {
		note += " · not in the CLIs yet, press s"
	}
	return m.t.Dim.Render(note)
}

func (m *manageScreen) Init() tea.Cmd {
	m.loading = true
	return tea.Batch(m.clis.Init(), m.spin.Tick, m.load(loadManageCmd()))
}

// Update gives the clis tab the keys and the mouse while it is open, minus
// Manage's own tab and sync keys, and every other message always: a result
// that lands while another tab is open must not be lost.
func (m *manageScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case manageTabMsg:
		m.tab, m.cursor = msg.tab, 0
		return m, nil
	case tea.KeyMsg:
		if m.onCLIs() && (m.clis.Capturing() || !key.Matches(msg, m.keyPrev, m.keyNext, m.keySync, m.keyAdopt, m.keyAuto)) {
			m.cliNote = ""
			return m, m.clis.Update(msg)
		}
		return m.update(msg)
	case tea.MouseMsg:
		if m.onCLIs() {
			return m, m.clis.Update(msg)
		}
		return m.update(msg)
	}
	cmd := m.clis.Update(msg)
	_, own := m.update(msg)
	return m, tea.Batch(cmd, own)
}

func (m *manageScreen) update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		if m.form != nil {
			m.form.setWidth(m.width)
		}
		return m, nil

	case tea.MouseMsg:
		if m.form == nil && !m.confirmRemove {
			m.cursor = clampIndex(m.cursor+wheelStep(msg), len(m.items[m.tab]))
		}
		return m, nil

	case spinner.TickMsg:
		if !m.loading && !m.syncing {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case manageLoadedMsg:
		if msg.gen != m.loadGen {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err.Error()
		} else {
			m.err = ""
			if msg.loadErr != nil {
				m.err = msg.loadErr.Error()
			}
			name := ""
			if items := m.items[m.tab]; m.cursor < len(items) {
				name = items[m.cursor].name
			}
			m.items = msg.items
			if i := slices.IndexFunc(m.items[m.tab], func(it manageItem) bool { return it.name == name }); i >= 0 {
				m.cursor = i
			}
			m.autoSync = msg.autoSync
			if msg.policySnapshot != nil {
				m.policySnapshot = msg.policySnapshot
			}
		}
		m.cursor = clampIndex(m.cursor, len(m.items[m.tab]))
		return m, nil

	case syncDoneMsg:
		if msg.skipped {
			if msg.gen == m.syncGen {
				m.syncing, m.unsynced = false, true
			}
			return m, nil
		}
		m.unsynced = false
		// An autosync or a Sync-screen apply carries gen 0 and leaves a running sync alone.
		if msg.gen == m.syncGen {
			m.syncing = false
			m.cliNote = ""
			if msg.err == nil && !msg.applied {
				m.cliNote = "already in sync"
				if msg.changes > 0 {
					m.cliNote = "synced · " + plural(msg.changes, "change")
				}
			}
		}
		m.syncChanges, m.syncNotes = msg.changes, msg.notes
		switch {
		case msg.err != nil:
			m.err = msg.err.Error()
			if !msg.applied && msg.lines != nil {
				m.pending = msg.pending
			}
			// The reload below clears m.err; the log keeps why the sync failed.
			m.syncLog = msg.lines
			if !slices.ContainsFunc(msg.lines, func(l string) bool { return strings.HasPrefix(l, "!") }) {
				m.syncLog = append(slices.Clone(msg.lines), "! sync failed: "+m.err)
			}
		default:
			m.syncLog = msg.lines
			m.pending = msg.pending
		}
		m.loading = true
		return m, tea.Batch(m.spin.Tick, m.load(loadManageCmd()))

	case syncAutoMsg:
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		m.err = ""
		m.autoSync = msg.on
		m.cliNote = "sync on launch off"
		if msg.on {
			m.cliNote = "sync on launch on"
		}
		return m, nil

	case editorFinishedMsg:
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		return m, tea.Batch(m.spin.Tick, tea.Sequence(m.load(loadManageCmd()), m.startSync(afterEdit)))

	case manageMutatedMsg:
		sub := m.inFlight
		if sub != nil && msg.seq == sub.seq {
			m.inFlight = nil
		} else {
			sub = nil
		}
		if msg.err != nil {
			m.err = msg.err.Error()
			if sub != nil && m.form == nil {
				m.form, m.formKind, m.editing, m.editingArgs = sub.f, sub.kind, sub.editing, sub.args
				m.form.err = m.err
				m.form.setWidth(m.width)
			}
			return m, nil
		}
		m.err, m.note = "", msg.what
		// A store edit is only real once it is materialized, and Sync is
		// idempotent. Adopt stays false, so adopting is still never automatic.
		m.loading = true
		return m, tea.Batch(m.spin.Tick, m.load(loadManageCmd()), m.startSync(afterEdit))

	case editMCPFormMsg, editPolicyFormMsg, editFormFailedMsg:
		m.handleEditLoadedMsg(msg)
		return m, nil

	case tea.KeyMsg:
		if m.form != nil {
			submitted, cancelled, cmd := m.form.Update(msg)
			switch {
			case cancelled:
				m.form = nil
				return m, nil
			case submitted:
				return m, m.submitForm()
			}
			return m, cmd
		}
		if m.confirmRemove {
			switch msg.String() {
			case "y", "Y":
				m.confirmRemove = false
				it, ok := m.confirmedItem()
				if !ok {
					m.note = m.confirmName + " is no longer in the list; nothing removed"
					return m, nil
				}
				return m, m.removeCmd(it)
			case "n", "N", "esc":
				m.confirmRemove = false
			}
			return m, nil
		}
		switch {
		case key.Matches(msg, m.keyNew) && m.tab.authorable():
			return m, m.openNewForm()
		case key.Matches(msg, m.keyEdit) && m.tab.editsFile():
			if len(m.items[m.tab]) > 0 {
				it := m.items[m.tab][m.cursor]
				if it.path != "" {
					return m, openEditorCmd(it.path)
				}
			}
			return m, nil
		case key.Matches(msg, m.keyEdit) && m.tab.authorable() && m.tab != tabSkills && m.tab != tabMemory:
			return m, m.openEditForm()
		case key.Matches(msg, m.keyRemove) && m.tab.authorable() && m.tab != tabMemory:
			if len(m.items[m.tab]) > 0 {
				m.confirmRemove = true
				m.confirmName = m.items[m.tab][m.cursor].name
			}
			return m, nil
		case key.Matches(msg, m.keyPrev):
			if m.tab > 0 {
				m.tab--
				m.cursor = 0
			}
		case key.Matches(msg, m.keyNext):
			if m.tab < manageTabCount-1 {
				m.tab++
				m.cursor = 0
			}
		case key.Matches(msg, m.keyUp):
			m.cursor = clampIndex(m.cursor-1, len(m.items[m.tab]))
		case key.Matches(msg, m.keyDown):
			m.cursor = clampIndex(m.cursor+1, len(m.items[m.tab]))
		case key.Matches(msg, m.keyToggle):
			if items := m.items[m.tab]; len(items) > 0 && m.tab.toggleable() {
				return m, tea.Batch(m.spin.Tick, tea.Sequence(m.load(m.bg.track(toggleCmd(m.tab, items[m.cursor].name))), m.startSync(afterEdit)))
			}
		case key.Matches(msg, m.keySync):
			if m.syncing {
				return m, nil
			}
			m.syncLog = nil
			return m, tea.Batch(m.spin.Tick, m.startSync(syncer.Request{}))
		case key.Matches(msg, m.keyAdopt):
			if m.syncing || len(m.pending) == 0 {
				return m, nil
			}
			m.syncLog = nil
			return m, tea.Batch(m.spin.Tick, m.startSync(syncer.Request{Adopt: true}))
		case key.Matches(msg, m.keyOpen):
			if m.tab.editsFile() {
				if items := m.items[m.tab]; len(items) > 0 {
					it := items[m.cursor]
					if it.path != "" {
						return m, openEditorCmd(it.path)
					}
				}
			}
		case key.Matches(msg, m.keyAuto):
			return m, m.bg.track(setAutoSyncCmd(!m.autoSync))
		case key.Matches(msg, m.keyLoad):
			m.loading = true
			return m, tea.Batch(m.spin.Tick, m.load(loadManageCmd()))
		}
	}
	return m, nil
}

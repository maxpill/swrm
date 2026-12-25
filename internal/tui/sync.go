// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

type syncPhase int

const (
	phaseScanning syncPhase = iota
	phaseQuestions
	phaseReady
	phaseApplying
	phaseDone
	phaseCancelled
)

type userChoice int

const (
	choiceUnset userChoice = iota
	choiceAdopt
	choiceKeepLocal
)

type syncQuestion struct {
	item   store.Adoptable
	choice userChoice
	cursor int // 0: Adopt (Recommended), 1: Keep local, 2: Adopt all, 3: Skip remaining
}

type syncPlanMsg struct {
	gen             int // the scan this answers; a cancelled one's result is dropped
	straightforward []string
	pending         []store.Adoptable
	diffs           []store.SyncDiff
	notes           []string
	err             error
}

type syncApplyDoneMsg struct {
	lines   []string
	notes   []string
	adopted []store.Adoptable
	pending []store.Adoptable
	errs    []error
	err     error
}

type syncScreen struct {
	t               *Theme
	spin            spinner.Model
	phase           syncPhase
	straightforward []string
	questions       []syncQuestion
	qIdx            int
	diffs           []store.SyncDiff
	notes           []string
	appliedLines    []string
	appliedNotes    []string
	appliedAdopted  []store.Adoptable
	appliedErrs     []error
	err             error
	scroll          scroller
	width, height   int
	// scanGen numbers the latest scan; cancelScan stops it.
	scanGen    int
	cancelScan context.CancelFunc

	// registry is the adapter set the sync commands run against. newRoot sets it from
	// the root, so the screen never looks up a global registry.
	registry adapter.Registry
	bg       *bgSync

	// Keys
	keyApply  key.Binding
	keyRescan key.Binding
	keyYes    key.Binding
	keyNo     key.Binding
	keyAll    key.Binding
	keySkip   key.Binding
	keyUp     key.Binding
	keyDown   key.Binding
	keyEnter  key.Binding
	keyBack   key.Binding
	keyPrev   key.Binding
	keyNext   key.Binding
}

func newSyncScreen(t *Theme) *syncScreen {
	return &syncScreen{
		t:         t,
		spin:      newSpinner(t),
		phase:     phaseScanning,
		keyApply:  key.NewBinding(key.WithKeys("enter", "s"), key.WithHelp("enter/s", "apply sync")),
		keyRescan: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "rescan")),
		keyYes:    key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "adopt")),
		keyNo:     key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "keep local")),
		keyAll:    key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "adopt all")),
		keySkip:   key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "skip remaining")),
		keyUp:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		keyDown:   key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		keyEnter:  key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm")),
		keyBack:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		keyPrev:   key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("h/←", "prev question")),
		keyNext:   key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("l/→", "next question")),
	}
}

func (s *syncScreen) ID() ScreenID    { return ScreenSync }
func (s *syncScreen) Capturing() bool { return s.phase == phaseQuestions }

func (s *syncScreen) Keys() []key.Binding {
	switch s.phase {
	case phaseQuestions:
		return []key.Binding{s.keyYes, s.keyNo, s.keyAll, s.keyEnter, s.keyBack}
	case phaseReady:
		keys := []key.Binding{s.keyApply, s.keyRescan}
		if len(s.questions) > 0 {
			keys = append(keys, key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←", "questions")))
		}
		return append(keys, s.keyBack)
	case phaseDone, phaseCancelled:
		return []key.Binding{s.keyRescan, s.keyBack}
	case phaseScanning:
		return []key.Binding{key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "stop the scan"))}
	default:
		return nil
	}
}

// helpKeys is every key the walkthrough has, whatever phase it is in.
func (s *syncScreen) helpKeys() []key.Binding {
	return []key.Binding{
		s.keyApply, s.keyRescan, s.keyYes, s.keyNo, s.keyAll, s.keySkip, s.keyPrev, s.keyNext,
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back / stop the scan")),
	}
}

func (s *syncScreen) Status() string {
	switch s.phase {
	case phaseScanning:
		return s.spin.View() + s.t.Dim.Render(" scanning vendor tools…")
	case phaseApplying:
		return s.spin.View() + s.t.Dim.Render(" applying synchronization…")
	case phaseCancelled:
		return s.t.Dim.Render("scan cancelled")
	case phaseQuestions:
		return s.t.Warn.Render(fmt.Sprintf("● question %d of %d", s.qIdx+1, len(s.questions)))
	case phaseReady:
		if s.err != nil {
			return s.t.Err.Render("● scan failed")
		}
		if len(s.questions) > 0 {
			return s.t.Warn.Render("● ready to sync with decisions")
		}
		return s.t.Good.Render("● ready to sync")
	case phaseDone:
		if len(s.appliedErrs) > 0 || s.err != nil {
			return s.t.Err.Render("● sync completed with errors")
		}
		return s.t.Good.Render("● sync complete")
	}
	return ""
}

func (s *syncScreen) Init() tea.Cmd {
	return s.startScan()
}

// startScan runs a dry-run sync under a context esc cancels.
func (s *syncScreen) startScan() tea.Cmd {
	s.stopScan()
	var ctx context.Context
	ctx, s.cancelScan = context.WithCancel(context.Background())
	s.phase = phaseScanning
	return tea.Batch(s.spin.Tick, scanSyncPlanCmd(ctx, s.registry, s.scanGen))
}

// stopScan cancels the scan in flight; whatever it still sends is dropped.
func (s *syncScreen) stopScan() {
	if s.cancelScan != nil {
		s.cancelScan()
		s.cancelScan = nil
	}
	s.scanGen++
}

func (s *syncScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if s.phase == phaseScanning || s.phase == phaseApplying {
			var cmd tea.Cmd
			s.spin, cmd = s.spin.Update(msg)
			return s, cmd
		}
		return s, nil

	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		return s, nil

	case syncPlanMsg:
		if msg.gen != s.scanGen || s.phase != phaseScanning {
			return s, nil
		}
		if s.cancelScan != nil {
			s.cancelScan()
			s.cancelScan = nil
		}
		s.scroll = scroller{}
		s.straightforward = msg.straightforward
		s.diffs = msg.diffs
		s.notes = msg.notes
		s.err = msg.err

		s.questions = nil
		for _, it := range msg.pending {
			s.questions = append(s.questions, syncQuestion{
				item:   it,
				choice: choiceKeepLocal, // adopting is never the default; y/a opt in
				cursor: 0,
			})
		}
		s.qIdx = 0

		if len(s.questions) > 0 {
			s.phase = phaseQuestions
		} else {
			s.phase = phaseReady
		}
		return s, nil

	case syncApplyDoneMsg:
		s.scroll = scroller{}
		s.phase = phaseDone
		s.appliedLines = msg.lines
		s.appliedNotes = msg.notes
		s.appliedAdopted = msg.adopted
		s.appliedErrs = msg.errs
		s.err = msg.err
		return s, nil

	case tea.MouseMsg:
		switch s.phase {
		case phaseReady:
			s.scroll.by(wheelStep(msg), lineCount(s.viewReady(s.frame())), s.frame().Height-syncHead)
		case phaseDone:
			s.scroll.by(wheelStep(msg), lineCount(s.viewDone(s.frame())), s.frame().Height-syncHead)
		}
		return s, nil

	case tea.KeyMsg:
		switch s.phase {
		case phaseScanning:
			if key.Matches(msg, s.keyBack) {
				s.stopScan()
				s.phase = phaseCancelled
			}
			return s, nil

		case phaseApplying:
			// An apply writes vendor files; it is never cut short.
			return s, nil

		case phaseQuestions:
			return s.updateQuestions(msg)

		case phaseReady:
			if s.scroll.scroll(msg, lineCount(s.viewReady(s.frame())), s.frame().Height-syncHead) {
				return s, nil
			}
			switch {
			case key.Matches(msg, s.keyApply):
				s.phase = phaseApplying
				adoptions := s.selectedAdoptions()
				return s, tea.Batch(s.spin.Tick, s.bg.track(applySyncPlanCmd(s.registry, adoptions)))
			case key.Matches(msg, s.keyRescan):
				return s, s.startScan()
			case key.Matches(msg, s.keyPrev):
				if len(s.questions) > 0 {
					s.phase = phaseQuestions
					s.qIdx = len(s.questions) - 1
				}
				return s, nil
			case key.Matches(msg, s.keyBack):
				return s, func() tea.Msg { return gotoScreenMsg{id: ScreenSessions} }
			}

		case phaseDone:
			if s.scroll.scroll(msg, lineCount(s.viewDone(s.frame())), s.frame().Height-syncHead) {
				return s, nil
			}
			switch {
			case key.Matches(msg, s.keyRescan):
				return s, s.startScan()
			case key.Matches(msg, s.keyBack):
				return s, func() tea.Msg { return gotoScreenMsg{id: ScreenSessions} }
			}

		case phaseCancelled:
			switch {
			case key.Matches(msg, s.keyRescan):
				return s, s.startScan()
			case key.Matches(msg, s.keyBack):
				return s, func() tea.Msg { return gotoScreenMsg{id: ScreenSessions} }
			}
		}
	}
	return s, nil
}

func (s *syncScreen) updateQuestions(msg tea.KeyMsg) (Screen, tea.Cmd) {
	if len(s.questions) == 0 {
		s.phase = phaseReady
		return s, nil
	}

	q := &s.questions[s.qIdx]

	switch {
	case key.Matches(msg, s.keyYes):
		q.choice = choiceAdopt
		return s.advanceQuestion()

	case key.Matches(msg, s.keyNo):
		q.choice = choiceKeepLocal
		return s.advanceQuestion()

	case key.Matches(msg, s.keyAll):
		for i := s.qIdx; i < len(s.questions); i++ {
			s.questions[i].choice = choiceAdopt
		}
		s.phase = phaseReady
		return s, nil

	case key.Matches(msg, s.keySkip):
		for i := s.qIdx; i < len(s.questions); i++ {
			s.questions[i].choice = choiceKeepLocal
		}
		s.phase = phaseReady
		return s, nil

	case key.Matches(msg, s.keyUp):
		if q.cursor > 0 {
			q.cursor--
		}
		return s, nil

	case key.Matches(msg, s.keyDown):
		if q.cursor < 3 {
			q.cursor++
		}
		return s, nil

	case key.Matches(msg, s.keyEnter):
		switch q.cursor {
		case 0:
			q.choice = choiceAdopt
			return s.advanceQuestion()
		case 1:
			q.choice = choiceKeepLocal
			return s.advanceQuestion()
		case 2:
			for i := s.qIdx; i < len(s.questions); i++ {
				s.questions[i].choice = choiceAdopt
			}
			s.phase = phaseReady
			return s, nil
		case 3:
			for i := s.qIdx; i < len(s.questions); i++ {
				s.questions[i].choice = choiceKeepLocal
			}
			s.phase = phaseReady
			return s, nil
		}

	case key.Matches(msg, s.keyPrev):
		if s.qIdx > 0 {
			s.qIdx--
		}
		return s, nil

	case key.Matches(msg, s.keyNext):
		return s.advanceQuestion()

	case key.Matches(msg, s.keyBack):
		s.phase = phaseReady
		return s, nil
	}

	return s, nil
}

func (s *syncScreen) advanceQuestion() (Screen, tea.Cmd) {
	if s.qIdx+1 < len(s.questions) {
		s.qIdx++
	} else {
		s.phase = phaseReady
	}
	return s, nil
}

func (s *syncScreen) selectedAdoptions() []store.Adoptable {
	var out []store.Adoptable
	for _, q := range s.questions {
		if q.choice == choiceAdopt {
			out = append(out, q.item)
		}
	}
	return out
}

// frame is the body the root gives this screen, for laying out in Update.
func (s *syncScreen) frame() Frame {
	return Frame{Width: s.width, Height: max(1, s.height-chromeHeight), T: s.t}
}

// syncHead is the title, its line and the blank under them, which stay put
// while a plan or a report scrolls.
const syncHead = 3

func (s *syncScreen) View(f Frame) string {
	t := s.t
	var b strings.Builder

	b.WriteString(t.Title.Render("sync walkthrough & reconcile") + "\n")
	b.WriteString(t.Faint.Render("Keep rules, MCP servers, skills, and policies aligned across all CLIs.") + "\n\n")

	switch s.phase {
	case phaseScanning:
		b.WriteString(s.spin.View() + " " + t.Title.Render("Scanning vendor configurations and store...") + "\n")
		b.WriteString(t.Dim.Render("Checking Claude, Codex, OpenCode, Antigravity, and Cursor for new or updated config.") + "\n")

	case phaseCancelled:
		b.WriteString(t.Dim.Render("Scan cancelled. Press r to scan again.") + "\n")

	case phaseApplying:
		b.WriteString(s.spin.View() + " " + t.Title.Render("Applying synchronization...") + "\n")
		b.WriteString(t.Dim.Render("Creating automatic backups, copying rules, linking skills, and updating MCP servers.") + "\n")

	case phaseQuestions:
		b.WriteString(s.viewQuestion(f))

	case phaseReady:
		b.WriteString(s.scroll.window(t, s.viewReady(f), f.Height-syncHead))

	case phaseDone:
		b.WriteString(s.scroll.window(t, s.viewDone(f), f.Height-syncHead))
	}

	return b.String()
}

func (s *syncScreen) viewQuestion(f Frame) string {
	t := s.t
	if len(s.questions) == 0 || s.qIdx >= len(s.questions) {
		return ""
	}

	q := s.questions[s.qIdx]
	it := q.item

	var b strings.Builder
	progress := fmt.Sprintf("Decision %d of %d", s.qIdx+1, len(s.questions))
	b.WriteString(t.Warn.Render("● "+progress) + "\n\n")

	kindTitle := strings.ToUpper(it.Kind)
	switch it.Kind {
	case "mcp":
		kindTitle = "MCP SERVER"
	case "skill":
		kindTitle = "SKILL"
	}

	b.WriteString(t.Title.Render(fmt.Sprintf("%s DISCOVERED: %s", kindTitle, it.Name)) + "\n")
	b.WriteString(t.Dim.Render("Found in: "+it.Where()) + "\n\n")

	fmt.Fprintf(&b, "Would you like swrm to adopt %q into central store management\nand automatically make it available across all your installed CLIs?\n\n", it.Name)

	options := []struct {
		key  string
		text string
		desc string
	}{
		{"y", "Yes, adopt and share across all CLIs (Recommended)", "Copies to swrm store and configures in every installed tool."},
		{"n", "No, keep private to " + it.CLI + " only", "Leaves untouched in " + it.CLI + " without adding to other CLIs."},
		{"a", "Adopt all remaining items", "Accepts all pending discoveries at once."},
		{"x", "Skip all remaining items", "Leaves all remaining discoveries in their vendor configs."},
	}

	cardWidth := min(f.Width-4, 80)
	for i, opt := range options {
		sel := q.cursor == i
		prefix := "  "
		if sel {
			prefix = "❯ "
		}
		hotkey := "[" + opt.key + "] "
		line := prefix + hotkey + opt.text
		if sel {
			b.WriteString(t.Highlight.Render(fmt.Sprintf("%-*s", cardWidth, line)) + "\n")
			if opt.desc != "" {
				b.WriteString("    " + t.Dim.Render(opt.desc) + "\n")
			}
		} else {
			b.WriteString(t.Text.Render(line) + "\n")
		}
	}

	b.WriteString("\n" + t.Faint.Render("↑/↓ select · enter confirm · y/n quick answer · a all · x skip · esc cancel"))
	return b.String()
}

func (s *syncScreen) viewReady(f Frame) string {
	t := s.t
	var b strings.Builder

	b.WriteString(t.Title.Render("SYNCHRONIZATION PLAN") + "\n\n")
	if s.err != nil {
		b.WriteString(wrapped(t.Err, "  ! ", s.err.Error(), f.Width) + "\n\n")
	}

	// 1. Straightforward auto-sync items
	b.WriteString(t.Good.Render("● Straightforward Actions (Safe & Automatic)") + "\n")
	if len(s.straightforward) == 0 {
		b.WriteString(t.Dim.Render("  ✓ Base configuration is up to date.") + "\n")
	} else {
		for _, line := range s.straightforward {
			b.WriteString(wrapped(lipgloss.NewStyle(), "  ✓ ", line, f.Width) + "\n")
		}
	}
	b.WriteString("\n")

	// 2. User decisions
	if len(s.questions) > 0 {
		b.WriteString(t.Title.Render("● Your Decisions") + "\n")
		for _, q := range s.questions {
			if q.choice == choiceAdopt {
				b.WriteString(t.Good.Render("  + Adopt "+q.item.Kind+": ") + t.Title.Render(q.item.Name) + t.Dim.Render(" (from "+q.item.CLI+") → share across all CLIs") + "\n")
			} else {
				b.WriteString(t.Dim.Render("  ○ Keep local "+q.item.Kind+": "+q.item.Name+" (in "+q.item.CLI+" only)") + "\n")
			}
		}
		b.WriteString("\n")
	}

	// 3. What applying will change, so the apply is not blind.
	if len(s.diffs) > 0 {
		b.WriteString(t.Title.Render("● Changes") + "\n")
		for _, d := range s.diffs {
			b.WriteString(t.Dim.Render("  "+d.CLI+" · "+d.Kind) + "\n")
			lines := strings.Split(strings.TrimRight(d.Text, "\n"), "\n")
			for _, l := range lines {
				clipped := clip(l, max(10, min(f.Width, 100)-4))
				switch {
				case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
					b.WriteString("    " + t.Good.Render(clipped) + "\n")
				case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
					b.WriteString("    " + t.Err.Render(clipped) + "\n")
				default:
					b.WriteString("    " + clipped + "\n")
				}
			}
		}
		b.WriteString("\n")
	}

	// Notes
	if len(s.notes) > 0 {
		b.WriteString(t.Dim.Render("● Notes") + "\n")
		for _, n := range s.notes {
			b.WriteString(wrapped(t.Dim, "  ℹ ", n, f.Width) + "\n")
		}
	}

	b.WriteString("\n" + t.Rule.Render(strings.Repeat("─", min(f.Width, 80))) + "\n")
	back := "[r] Rescan · [esc] Sessions"
	if len(s.questions) > 0 {
		back = "[r] Rescan · [←] Questions · [esc] Sessions"
	}
	applyLabel := "[enter] or [s] Apply"
	if s.err != nil {
		applyLabel = "[enter] or [s] Apply unaffected"
	}
	b.WriteString(t.Title.Render(applyLabel) + "   " + t.Faint.Render(back))

	return b.String()
}

func (s *syncScreen) viewDone(f Frame) string {
	t := s.t
	var b strings.Builder

	if len(s.appliedErrs) > 0 || s.err != nil {
		b.WriteString(t.Err.Render("● Synchronization completed with warnings:") + "\n\n")
		if s.err != nil {
			b.WriteString(wrapped(t.Err, "  ! ", s.err.Error(), f.Width) + "\n")
		}
		for _, e := range s.appliedErrs {
			b.WriteString(wrapped(t.Err, "  ! ", e.Error(), f.Width) + "\n")
		}
		b.WriteString("\n")
	} else {
		b.WriteString(t.Good.Render("✓ Synchronization completed successfully!") + "\n\n")
	}

	if len(s.appliedAdopted) > 0 {
		b.WriteString(t.Title.Render("Adopted Items:") + "\n")
		for _, it := range s.appliedAdopted {
			b.WriteString(t.Good.Render("  ✓ "+it.Kind+": ") + t.Title.Render(it.Name) + t.Dim.Render(" (adopted from "+it.CLI+")") + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString(t.Title.Render("Updated Vendor Configurations:") + "\n")
	if len(s.appliedLines) == 0 {
		b.WriteString(t.Dim.Render("  All CLI targets were already in sync.") + "\n")
	} else {
		for _, line := range s.appliedLines {
			b.WriteString(wrapped(lipgloss.NewStyle(), "  ✓ ", line, f.Width) + "\n")
		}
	}
	if len(s.appliedNotes) > 0 {
		b.WriteString("\n" + t.Dim.Render("Notes:") + "\n")
		for _, n := range s.appliedNotes {
			b.WriteString(wrapped(t.Dim, "  ℹ ", n, f.Width) + "\n")
		}
	}

	b.WriteString("\n" + t.Rule.Render(strings.Repeat("─", min(f.Width, 80))) + "\n")
	b.WriteString(t.Title.Render("[esc] Return to sessions") + "   " + t.Faint.Render("[r] Rescan"))

	return b.String()
}

// detectTimeout bounds asking every CLI whether it is installed.
var detectTimeout = 10 * time.Second

func scanSyncPlanCmd(ctx context.Context, reg adapter.Registry, gen int) tea.Cmd {
	return func() tea.Msg {
		res, err := syncer.Run(ctx, store.Default(), reg, syncer.Request{DryRun: true})
		return syncPlanMsg{
			gen:             gen,
			straightforward: res.Lines,
			pending:         res.Pending,
			diffs:           res.Diffs,
			notes:           res.Notes,
			err:             errors.Join(append([]error{err}, res.Errs...)...),
		}
	}
}

func applySyncPlanCmd(reg adapter.Registry, adoptions []store.Adoptable) tea.Cmd {
	return func() tea.Msg {
		l := store.Default()
		ctx, cancel := context.WithTimeout(context.Background(), syncLimit)
		defer cancel()

		var adopted []store.Adoptable
		var errs []error
		if len(adoptions) > 0 {
			// Adopt rewrites the store; a background sync must not interleave.
			if err := l.Locked(ctx, func() (err error) {
				adopted, err = l.Adopt(adoptions)
				return err
			}); err != nil {
				errs = append(errs, err)
			}
		}
		res, err := syncer.Run(ctx, l, reg, syncer.Request{})
		return syncApplyDoneMsg{
			lines:   res.Lines,
			notes:   res.Notes,
			adopted: adopted,
			pending: res.Pending,
			errs:    append(errs, res.Errs...),
			err:     err,
		}
	}
}

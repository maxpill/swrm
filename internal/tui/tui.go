// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package tui is the swrm terminal UI. Iron rule: no synchronous I/O in
// Update or View — the first paint comes from the disk cache alone, and
// every refresh is a tea.Cmd resolving to a typed message.
//
// The UI is a set of Screens behind a root that owns the terminal, the
// theme, and the global keymap. A screen never draws its own header or
// status bar and never reaches for another screen's state.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

// Options configure a TUI run. The zero value opens the session browser.
type Options struct {
	Start    ScreenID
	Registry adapter.Registry // optional; falls back to the package-global adapter set
}

// Run opens the TUI and, when the user picks a session, returns after
// exec'ing the CLI in swrm's place.
func Run(opts Options) error {
	r := newRoot(opts)
	r.bg.fresh = func(note func(string)) {
		syncer.BeforeLaunch(context.Background(), store.Default(), r.registry, note)
	}
	out, err := tea.NewProgram(r, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithFPS(120)).Run()
	// Exiting or exec'ing under the startup sync kills it mid-write.
	r.bg.wait(syncGrace, func(d time.Duration) { fmt.Fprintf(os.Stderr, "finishing sync (waiting up to %s)…\n", d) })
	if err != nil {
		return err
	}
	final, ok := out.(*root)
	if !ok || final.resume == nil {
		return nil
	}
	r.bg.fresh(func(s string) { fmt.Fprintln(os.Stderr, "swrm:", s) })
	if final.resumeNote != "" {
		fmt.Fprintln(os.Stderr, "swrm:", final.resumeNote)
	}
	guardEnv := final.resumeEnv
	if guardEnv == nil {
		guardEnv = os.Environ()
	}
	res := guard.CheckAll(context.Background(), final.resumeCLI, guardEnv)
	switch res.Level {
	case guard.Warn:
		fmt.Fprintln(os.Stderr, res.Message)
	case guard.Block:
		if final.resumeUndo != nil {
			final.resumeUndo()
		}
		return fmt.Errorf("%s", res.Message)
	}
	spec := *final.resume
	// A handoff's prompt is the whole conversation.
	args := make([]string, len(spec.Args))
	for i, a := range spec.Args {
		args[i] = process.ShortArg(onOneLine(a))
	}
	fmt.Printf("→ %s %s (in %s)\n", spec.Cmd, strings.Join(args, " "), spec.Dir)
	if final.resumeEnv != nil {
		return launch.ExecEnv(spec, final.resumeEnv)
	}
	return launch.Exec(spec)
}

// globalKeys are handled by the root on every screen — but only when the
// active screen isn't capturing text, with the deliberate exception of
// NextAlways/PrevAlways.
//
// The contract the whole UI keeps to: tab/shift+tab move between screens,
// ←/→ move between segments inside a screen, ↑/↓ move within a list. A key
// means one thing everywhere.
type globalKeys struct {
	Help                   key.Binding
	Quit                   key.Binding
	Screen                 key.Binding
	Next                   key.Binding
	Prev                   key.Binding
	NextAlways, PrevAlways key.Binding

	// Nav closes the footer on every screen, and is worth the space even when
	// a screen's own hints don't fit: everything they leave out is behind "?".
	Nav        []key.Binding
	NavCapture []key.Binding
}

func newGlobalKeys() globalKeys {
	return globalKeys{
		Help:   key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "keys")),
		Quit:   key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
		Screen: key.NewBinding(key.WithKeys("1", "2", "3", "4", "5"), key.WithHelp("1-5", "screens")),
		Next:   key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next screen")),
		Prev:   key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "prev screen")),
		// ctrl+arrows work even while a text field has focus. Without them
		// a focused filter or search input would swallow every plain key and
		// there'd be no way off that screen.
		NextAlways: key.NewBinding(key.WithKeys("ctrl+right"), key.WithHelp("ctrl+→", "next screen")),
		PrevAlways: key.NewBinding(key.WithKeys("ctrl+left"), key.WithHelp("ctrl+←", "prev screen")),

		Nav: []key.Binding{
			key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "keys")),
		},
		NavCapture: []key.Binding{
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		},
	}
}

type root struct {
	screens [screenCount]Screen
	// started marks screens whose Init has run, so a screen you never open
	// costs nothing.
	started  [screenCount]bool
	active   ScreenID
	theme    *Theme
	keys     globalKeys
	width    int
	height   int
	showHelp bool
	// helpReader puts the reader's keys first: it is what help was opened from.
	helpReader bool
	// help scrolls: the reference is longer than a short terminal.
	help       viewport.Model
	resumeEnv  []string
	resumeNote string

	resume     *process.Spec
	resumeCLI  string
	resumeUndo func()

	// registry is the adapter set the TUI runs against. newRoot builds it once and
	// threads it through to operations that need adapter metadata. An empty
	// Options.Registry falls back to the package-level adapter set.
	registry adapter.Registry

	// bg tracks the startup sync and every write for Run.
	bg *bgSync

	// syncState is what the background sync last reported, shown as a glyph
	// in the header. Zero (unknown) until the first sync completes.
	syncState syncState
	// syncOffReason is why sync is off, shown beside the glyph.
	syncOffReason string

	// looping marks a loop that runs, whichever screen is on show.
	looping bool

	// clip is an OSC 52 copy that frames carry until clipSentMsg with clipSeq.
	clip    string
	clipSeq int
}

// clipHold is how long frames carry an OSC 52 copy: a frame is only painted
// on the renderer's next tick, and a later one may replace it before then.
const clipHold = 250 * time.Millisecond

type clipSentMsg struct{ seq int }

func newRoot(opts Options) *root {
	// Read while NewTheme waits for the terminal to answer.
	loaded := make(chan *session.Cache, 1)
	go func() {
		cache, _ := session.Load(config.SessionCachePath())
		loaded <- cache
	}()
	t := NewTheme()
	reg := opts.Registry
	if reg.All() == nil {
		// Default registry: every adapter the package has. The TUI is
		// happy to work with a smaller explicit registry — a future
		// caller can pass one in Options — but when none is supplied we
		// still need to honour what other tests registered.
		reg = defaultRegistry()
	}
	r := &root{theme: t, active: opts.Start, keys: newGlobalKeys(), help: viewport.New(0, 0), registry: reg, bg: &bgSync{}}
	r.screens[ScreenSessions] = newSessionsScreenWith(t, <-loaded)
	r.screens[ScreenStats] = newStatsScreen(t)
	r.screens[ScreenManage] = newManageScreen(t)
	r.screens[ScreenSync] = newSyncScreen(t)
	r.screens[ScreenLoop] = newLoopScreen(t)
	if sync, ok := r.screens[ScreenSync].(*syncScreen); ok {
		sync.registry = reg
	}
	if mgr, ok := r.screens[ScreenManage].(*manageScreen); ok {
		mgr.registry = reg
		mgr.bg = r.bg
		mgr.clis.registry, mgr.clis.bg = reg, r.bg
	}
	if sync, ok := r.screens[ScreenSync].(*syncScreen); ok {
		sync.bg = r.bg
	}
	if s, ok := r.screens[ScreenSessions].(*sessionsScreen); ok {
		s.bg = r.bg
	}
	if s, ok := r.screens[ScreenLoop].(*loopScreen); ok {
		s.registry, s.bg = reg, r.bg
	}
	return r
}

// defaultRegistry returns a registry built from the package-level
// adapter set. Tests use it to keep their fixtures self-contained.
func defaultRegistry() adapter.Registry {
	all := adapter.All()
	if len(all) == 0 {
		return adapter.Registry{}
	}
	r, err := adapter.NewRegistry(all...)
	if err != nil {
		return adapter.Registry{}
	}
	return r
}

func (r *root) Init() tea.Cmd {
	// Only the starting screen initialises; the rest do so lazily on first
	// visit, so opening swrm never pays for screens you don't look at.
	r.started[r.active] = true
	return tea.Batch(r.screens[r.active].Init(), tea.EnterAltScreen, autoSyncCmd(r.registry, r.bg), loopPulse(0))
}

// pulseEvery is how often swrm looks whether a loop runs, on any screen.
const pulseEvery = 5 * time.Second

type loopPulseMsg struct{ running bool }

func loopPulse(after time.Duration) tea.Cmd {
	return tea.Tick(after, func(time.Time) tea.Msg {
		loops, _ := readLoops()
		return loopPulseMsg{running: loopsRunning(loops) > 0}
	})
}

func (r *root) goTo(id ScreenID) tea.Cmd {
	if id < 0 || id >= screenCount {
		return nil
	}
	r.active = id
	if r.started[id] {
		return nil
	}
	r.started[id] = true
	return r.screens[id].Init()
}

func (r *root) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		r.width, r.height = msg.Width, msg.Height
		r.sizeHelp()
		if r.showHelp {
			r.help.SetContent(r.helpBody())
		}
		// Screens need the size too (viewports, wrapping).
		var cmds []tea.Cmd
		for id := ScreenID(0); id < screenCount; id++ {
			s, cmd := r.screens[id].Update(msg)
			r.screens[id] = s
			cmds = append(cmds, cmd)
		}
		return r, tea.Batch(cmds...)

	case gotoScreenMsg:
		return r, r.goTo(msg.id)

	case loopPulseMsg:
		r.looping = msg.running
		return r, loopPulse(pulseEvery)

	case loopsMsg:
		if msg.err == nil {
			r.looping = loopsRunning(msg.loops) > 0
		}

	case openChatMsg:
		if msg.err == nil {
			return r, tea.Batch(r.goTo(ScreenSessions), r.broadcast(msg))
		}

	case readerHelpMsg:
		r.openHelp(true)
		return r, nil

	case syncApplyDoneMsg:
		switch {
		case len(msg.errs) > 0 || msg.err != nil:
			r.syncState = syncErrored
		case len(msg.pending) > 0:
			r.syncState = syncPending
		default:
			r.syncState = syncOK
		}
		sManage, cmdManage := r.screens[ScreenManage].Update(syncDoneMsg{
			lines: append(slices.Clone(msg.lines), msg.notes...), err: errors.Join(append([]error{msg.err}, msg.errs...)...),
			applied: true, pending: msg.pending, changes: len(msg.lines), notes: len(msg.notes),
		})
		r.screens[ScreenManage] = sManage
		sSync, cmdSync := r.screens[ScreenSync].Update(msg)
		r.screens[ScreenSync] = sSync
		return r, tea.Batch(cmdManage, cmdSync)

	case autoSyncDoneMsg:
		switch {
		case msg.off:
			r.syncState, r.syncOffReason = syncOff, msg.err.Error()
		case msg.err != nil || len(msg.report.Errs) > 0:
			r.syncState = syncErrored
		case len(msg.report.Pending) > 0:
			r.syncState = syncPending
		default:
			r.syncState = syncOK
		}
		// Deliver to Manage even when it is not the active screen, so its
		// pending list is already right the first time you open it.
		done := syncDoneMsg{lines: syncReportLines(msg.report), pending: msg.report.Pending, changes: len(msg.report.Lines), notes: len(msg.report.Notes)}
		if msg.err != nil {
			done = syncDoneMsg{err: msg.err}
		} else if len(msg.report.Errs) > 0 {
			done.err = errors.Join(msg.report.Errs...)
		}
		s, cmd := r.screens[ScreenManage].Update(done)
		r.screens[ScreenManage] = s
		return r, cmd

	case syncDoneMsg:
		switch {
		case msg.skipped:
		case msg.err != nil:
			r.syncState = syncErrored
		case len(msg.pending) > 0:
			r.syncState = syncPending
		default:
			r.syncState = syncOK
		}

	case copiedMsg:
		var clear tea.Cmd
		if msg.osc52 != "" {
			r.clip = ansi.SetSystemClipboard(msg.osc52)
			r.clipSeq++
			seq := r.clipSeq
			clear = tea.Tick(clipHold, func(time.Time) tea.Msg { return clipSentMsg{seq} })
		}
		return r, tea.Batch(r.broadcast(msg), clear)

	case clipSentMsg:
		if msg.seq == r.clipSeq {
			r.clip = ""
		}
		return r, nil

	case resumeMsg:
		spec := msg.spec
		r.resume, r.resumeCLI, r.resumeEnv, r.resumeNote, r.resumeUndo = &spec, msg.cli, msg.env, msg.note, msg.undo
		return r, tea.Quit

	case tea.MouseMsg:
		if r.showHelp {
			r.help.SetYOffset(r.help.YOffset + wheelStep(msg))
			return r, nil
		}

	case tea.KeyMsg:
		if k := msg.String(); k == "ctrl+c" {
			return r, tea.Quit
		}
		if r.showHelp {
			return r, r.updateHelp(msg)
		}
		// ctrl+arrows cycle unconditionally — they are the only way out of a
		// screen whose text input is capturing everything else.
		switch {
		case key.Matches(msg, r.keys.NextAlways):
			return r, r.goTo((r.active + 1) % screenCount)
		case key.Matches(msg, r.keys.PrevAlways):
			return r, r.goTo((r.active - 1 + screenCount) % screenCount)
		}
		if !r.screens[r.active].Capturing() {
			switch {
			case key.Matches(msg, r.keys.Next):
				return r, r.goTo((r.active + 1) % screenCount)
			case key.Matches(msg, r.keys.Prev):
				return r, r.goTo((r.active - 1 + screenCount) % screenCount)
			case key.Matches(msg, r.keys.Help):
				r.openHelp(false)
				return r, nil
			case key.Matches(msg, r.keys.Quit):
				return r, tea.Quit
			case key.Matches(msg, r.keys.Screen):
				return r, r.goTo(ScreenID(msg.String()[0] - '1'))
			}
		}
	}

	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg:
	default:
		return r, r.broadcast(msg)
	}

	s, cmd := r.screens[r.active].Update(msg)
	r.screens[r.active] = s
	return r, cmd
}

// broadcast hands msg to every screen. An async result must land wherever its
// screen is, not only when it is on show, or a scan/stats/plan finished after
// you tabbed away is lost and its screen stays busy forever. Spinner ticks
// carry the spinner's ID, so the others ignore them.
func (r *root) broadcast(msg tea.Msg) tea.Cmd {
	cmds := make([]tea.Cmd, 0, screenCount)
	for id := ScreenID(0); id < screenCount; id++ {
		s, cmd := r.screens[id].Update(msg)
		r.screens[id] = s
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

const (
	// headerHeight is the tabs and the blank line under them.
	headerHeight = 2
	// chromeHeight adds a blank line and the status line below the body.
	chromeHeight = headerHeight + 2
)

func (r *root) View() string {
	if r.width == 0 {
		return ""
	}
	if r.clip != "" {
		// The last line: the renderer drops top lines from a frame that is too tall.
		out := r.draw()
		i := strings.LastIndexByte(out, '\n')
		return out[:i+1] + r.clip + out[i+1:]
	}
	return r.draw()
}

func (r *root) draw() string {
	if r.showHelp {
		return r.viewHelp()
	}
	screen := r.screens[r.active]
	frame := Frame{Width: r.width, Height: max(1, r.height-chromeHeight), T: r.theme}

	body := screen.View(frame)
	// Pin the status bar to the bottom rather than letting it float up under
	// short content, and cut a tall body: the terminal keeps a frame's last
	// rows, so overflow pushed the header off the top.
	if lines := strings.Split(body, "\n"); len(lines) > frame.Height {
		body = strings.Join(lines[:frame.Height], "\n")
	} else if n := len(lines); n < frame.Height {
		body += strings.Repeat("\n", frame.Height-n)
	}

	// A capturing screen swallows "?", so advertising it there would be a lie.
	nav := r.keys.Nav
	if screen.Capturing() {
		nav = r.keys.NavCapture
	}
	keys := screen.Keys()
	// Unless it answers "?" itself, as the reader does: then that key closes the
	// footer there too, where a narrow terminal does not cut it.
	if i := slices.IndexFunc(keys, func(k key.Binding) bool { return k.Help().Key == "?" }); i >= 0 {
		nav, keys = r.keys.Nav, slices.Delete(slices.Clone(keys), i, i+1)
	}
	// A screen that already says what esc does must not get a second "esc".
	nav = slices.DeleteFunc(slices.Clone(nav), func(n key.Binding) bool {
		return slices.ContainsFunc(keys, func(k key.Binding) bool { return k.Help().Key == n.Help().Key })
	})
	status := screen.Status()
	hints := hintLine(r.theme, keys, nav,
		max(10, r.width-lipgloss.Width(status)-2))
	head := ""
	if h, ok := screen.(headed); ok {
		head = h.Header(r.width)
	}
	if head == "" {
		head = header(r.theme, r.active, r.syncGlyph(), r.looping, r.width) + "\n"
	}
	return clipLines(head+"\n"+body, r.width) + "\n\n" +
		statusBar(r.width, status, hints)
}

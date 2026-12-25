// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/loop"
)

// loopEvery is how often the loops are read while swrm is open.
const loopEvery = 2 * time.Second

// The outside world of the loop screen; tests replace it.
var (
	readLoops     = loop.List
	readRounds    = loop.RoundsOf
	startLoop     = loop.Start
	stopLoop      = loop.Stop
	resumeLoop    = loop.Resume
	loopPreflight = loop.Preflight
)

type (
	// loopsMsg is one read of every loop and of the rounds of the selected one.
	loopsMsg struct {
		gen    int
		loops  []loop.View
		of     string
		rounds []loop.Round
		err    error
	}
	// loopStartedMsg answers a start and a resume.
	loopStartedMsg struct {
		loop    loop.Loop
		notes   []string
		resumed bool
		err     error
	}
	loopStoppedMsg struct {
		id         string
		afterRound bool
		err        error
	}
)

// loopScreen lists the loops, shows what their agents do and starts new ones.
// Each runs in a process of its own: this screen only reads what it writes.
type loopScreen struct {
	t             *Theme
	spin          spinner.Model
	bg            *bgSync
	registry      adapter.Registry
	workDir, home string // at construction; Update never stats them
	now           func() time.Time
	width, height int

	// gen numbers the latest read, so there is one chain of them.
	gen    int
	read   bool
	loops  []loop.View
	cursor int
	// rounds are those of the loop called of.
	rounds []loop.Round
	of     string
	// open shows the selected loop on the whole screen.
	open   bool
	scroll scroller
	// next is selected once a read lists it.
	next string

	busy, err, note string
	ask             *question
	form            *loopForm
	// sent is the submitted form, reopened when its loop does not start, and
	// draft the prompt of one that was cancelled.
	sent  *loopForm
	draft string

	keyUp, keyDown, keyNew, keyOpen, keyStop, keyResume, keyBack key.Binding
}

func newLoopScreen(t *Theme) *loopScreen {
	wd, _ := os.Getwd()
	home, _ := config.UserHome()
	return &loopScreen{
		t: t, spin: newSpinner(t), workDir: wd, home: home, now: time.Now,
		keyUp:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "move")),
		keyDown:   key.NewBinding(key.WithKeys("down", "j")),
		keyNew:    key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new loop")),
		keyOpen:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "details")),
		keyStop:   key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "stop")),
		keyResume: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "resume")),
		keyBack:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	}
}

func (s *loopScreen) ID() ScreenID { return ScreenLoop }

// Capturing covers the question too: its letters must not reach the root.
func (s *loopScreen) Capturing() bool { return s.form != nil || s.ask != nil }

func (s *loopScreen) Keys() []key.Binding {
	switch {
	case s.form != nil:
		return s.form.keys()
	case s.ask != nil:
		return s.ask.keys()
	}
	v, ok := s.selected()
	if !ok {
		return []key.Binding{s.keyNew}
	}
	act := s.keyResume
	if v.Running {
		act = s.keyStop
	}
	if s.open {
		return []key.Binding{act, s.keyBack}
	}
	return []key.Binding{s.keyNew, s.keyOpen, act}
}

// helpKeys is every key the screen has, whatever is selected.
func (s *loopScreen) helpKeys() []key.Binding {
	return []key.Binding{s.keyUp, s.keyNew, s.keyOpen, s.keyStop, s.keyResume, s.keyBack}
}

func (s *loopScreen) Status() string {
	switch {
	case s.busy != "":
		return s.spin.View() + s.t.Dim.Render(" "+s.busy)
	case s.note != "":
		return s.t.Dim.Render(s.note)
	case !s.read || len(s.loops) == 0:
		return ""
	}
	running := 0
	for _, v := range s.loops {
		if v.Running {
			running++
		}
	}
	says := s.t.Dim.Render(plural(len(s.loops), "loop"))
	if running > 0 {
		says = s.t.Good.Render("● "+plural(running, "loop")+" running") + s.t.Faint.Render(" · ") + s.t.Dim.Render(plural(len(s.loops), "loop")+" in all")
	}
	return says
}

func (s *loopScreen) selected() (loop.View, bool) {
	if s.cursor < 0 || s.cursor >= len(s.loops) {
		return loop.View{}, false
	}
	return s.loops[s.cursor], true
}

func (s *loopScreen) Init() tea.Cmd { return s.readCmd(0) }

// readCmd reads the loops after a while and replaces the read that waits.
func (s *loopScreen) readCmd(after time.Duration) tea.Cmd {
	s.gen++
	gen, id := s.gen, s.next
	if v, ok := s.selected(); ok && id == "" {
		id = v.ID
	}
	read := func() tea.Msg {
		msg := loopsMsg{gen: gen, of: id}
		msg.loops, msg.err = readLoops()
		if msg.of == "" && len(msg.loops) > 0 {
			msg.of = msg.loops[0].ID
		}
		if msg.of != "" {
			var err error
			msg.rounds, err = readRounds(msg.of)
			msg.err = errors.Join(msg.err, err)
		}
		return msg
	}
	if after == 0 {
		return read
	}
	return tea.Tick(after, func(time.Time) tea.Msg { return read() })
}

func (s *loopScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		if s.form != nil {
			s.form.setWidth(s.width)
		}

	case spinner.TickMsg:
		if s.busy == "" {
			return s, nil
		}
		var cmd tea.Cmd
		s.spin, cmd = s.spin.Update(msg)
		return s, cmd

	case loopsMsg:
		return s, s.applyRead(msg)

	case loopFormMsg:
		s.busy = ""
		if msg.err != nil {
			s.err = msg.err.Error()
			return s, nil
		}
		s.form = newLoopForm(s.t, msg, tildePath(s.workDir, s.home), s.draft)
		s.form.setWidth(s.width)

	case loopCheckedMsg:
		return s, s.applyCheck(msg)

	case loopStartedMsg:
		return s, s.applyStart(msg)

	case loopStoppedMsg:
		s.busy = ""
		switch {
		case msg.err != nil:
			s.err = msg.err.Error()
		case msg.afterRound:
			s.note = msg.id + " ends after the running rounds"
		default:
			s.note = msg.id + " stopped"
		}
		return s, s.readCmd(0)

	case tea.MouseMsg:
		return s, s.wheel(wheelStep(msg))

	case tea.KeyMsg:
		return s, s.updateKey(msg)
	}
	return s, nil
}

// applyRead takes a read, keeps the selected loop selected and starts the next.
func (s *loopScreen) applyRead(msg loopsMsg) tea.Cmd {
	if msg.gen != s.gen {
		return nil
	}
	keep := s.next
	if v, ok := s.selected(); ok && keep == "" {
		keep = v.ID
	}
	s.read, s.loops, s.rounds, s.of = true, msg.loops, msg.rounds, msg.of
	if msg.err != nil {
		s.err = msg.err.Error()
	}
	if i := slices.IndexFunc(s.loops, func(v loop.View) bool { return v.ID == keep }); i >= 0 {
		s.cursor, s.next = i, ""
	}
	s.cursor = clampIndex(s.cursor, len(s.loops))
	s.open = s.open && len(s.loops) > 0
	return s.readCmd(loopEvery)
}

func (s *loopScreen) applyStart(msg loopStartedMsg) tea.Cmd {
	s.busy = ""
	if msg.err != nil {
		if msg.resumed || s.sent == nil {
			s.err = msg.err.Error()
			return nil
		}
		s.form, s.sent = s.sent, nil
		s.form.err = msg.err.Error()
		return nil
	}
	s.sent, s.next = nil, msg.loop.ID
	if !msg.resumed {
		s.draft = ""
	}
	s.note = msg.loop.ID + " runs in the background, also after you close swrm"
	if len(msg.notes) > 0 {
		s.note += " · " + onOneLine(msg.notes[0])
	}
	return s.readCmd(0)
}

func (s *loopScreen) wheel(step int) tea.Cmd {
	switch {
	case step == 0 || s.Capturing():
		return nil
	case s.open:
		s.scroll.by(step, lineCount(s.opened()), s.bodyHeight())
		return nil
	}
	return s.move(step)
}

func (s *loopScreen) move(delta int) tea.Cmd {
	was := s.cursor
	if s.cursor = clampIndex(s.cursor+delta, len(s.loops)); s.cursor == was {
		return nil
	}
	s.next = ""
	return s.readCmd(0)
}

func (s *loopScreen) updateKey(msg tea.KeyMsg) tea.Cmd {
	switch {
	case s.form != nil:
		return s.updateForm(msg)
	case s.ask != nil:
		do, done := s.ask.answer(msg)
		if !done {
			return nil
		}
		s.ask = nil
		if do != nil {
			return do()
		}
		// A start that was not confirmed goes back to its form.
		s.form, s.sent = s.sent, nil
		return nil
	}
	s.err, s.note = "", ""
	if s.open {
		if s.scroll.scroll(msg, lineCount(s.opened()), s.bodyHeight()) {
			return nil
		}
		if key.Matches(msg, s.keyBack) {
			s.open = false
			return nil
		}
	}
	switch {
	case key.Matches(msg, s.keyUp):
		return s.move(-1)
	case key.Matches(msg, s.keyDown):
		return s.move(1)
	case s.busy != "":
		return nil
	case key.Matches(msg, s.keyNew):
		s.open = false
		return s.run("looking for installed CLIs…", loopFormCmd(s.registry, s.workDir))
	}
	v, ok := s.selected()
	if !ok {
		return nil
	}
	switch {
	case key.Matches(msg, s.keyOpen):
		s.open, s.scroll = true, scroller{}
	case key.Matches(msg, s.keyStop) && v.Running:
		s.askStop(v)
	case key.Matches(msg, s.keyResume) && !v.Running:
		id := v.ID
		return s.run("starting "+id+"…", s.launch(func(ctx context.Context) loopStartedMsg {
			l, err := resumeLoop(ctx, id, time.Time{})
			return loopStartedMsg{loop: l, resumed: true, err: err}
		}))
	}
	return nil
}

// run shows what is going on until cmd's message lands.
func (s *loopScreen) run(busy string, cmd tea.Cmd) tea.Cmd {
	s.busy = busy
	return tea.Batch(s.spin.Tick, cmd)
}

// launch starts agents on a settled config; leaving swrm waits for it, or half
// a loop would stay behind.
func (s *loopScreen) launch(start func(context.Context) loopStartedMsg) tea.Cmd {
	return s.bg.settled(s.bg.track(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), syncLimit)
		defer cancel()
		return start(ctx)
	}))
}

func (s *loopScreen) askStop(v loop.View) {
	stop := func(afterRound bool) func() tea.Cmd {
		return func() tea.Cmd {
			return s.run("stopping "+v.ID+"…", s.bg.track(func() tea.Msg {
				return loopStoppedMsg{id: v.ID, afterRound: afterRound, err: stopLoop(context.Background(), v.ID, afterRound)}
			}))
		}
	}
	s.ask = &question{title: "stop " + v.ID + "?", answers: []answer{
		{key: "y", label: "now", about: "the running rounds end unfinished", do: stop(false)},
		{key: "a", label: "after", about: "the running rounds finish, no new one starts", do: stop(true)},
		{key: "n", label: "no", about: "it goes on"},
	}}
}

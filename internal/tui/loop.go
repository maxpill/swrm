// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/loop"
)

// How often the loops are read: while the one on show runs, and otherwise.
const (
	loopEvery     = time.Second
	loopEveryIdle = 5 * time.Second
)

// The outside world of the loop screen; tests replace it.
var (
	readLoops      = loop.List
	readRounds     = loop.RoundsOf
	readLoopLive   = loop.LiveOf
	startLoop      = loop.Start
	stopLoop       = loop.Stop
	resumeLoop     = loop.Resume
	changeLoop     = loop.Change
	stopLoopAgent  = loop.StopAgent
	startLoopAgent = loop.StartAgent
	untakenOfLoop  = loop.Untaken
	removeLoop     = loop.Remove
)

type (
	// loopsMsg is one read of every loop, and of the rounds and the live lines of
	// the one called of.
	loopsMsg struct {
		gen    int
		loops  []loop.View
		of     string
		rounds []loop.Round
		live   [][]loop.Line
		err    error
	}
	// loopDoneMsg answers whatever was done to a loop. id is selected next.
	loopDoneMsg struct {
		id, note string
		err      error
	}
	// loopUntakenMsg is whose work a removal would lose.
	loopUntakenMsg struct {
		id     string
		agents []string
		err    error
	}
)

// loopScreen shows what the agents of a loop do right now, and starts, changes
// and ends loops. Each runs in a process of its own: this screen reads what it
// writes.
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
	// agent is the selected one, by its place in the loop.
	agent int
	// rounds and live belong to the loop called of; live is per agent.
	of     string
	rounds []loop.Round
	live   [][]loop.Line
	// inRounds shows the rounds of the selected agent, and round is the number of
	// the selected one, 0 for the newest.
	inRounds bool
	round    int
	answer   scroller
	// next is selected once a read lists it.
	next string

	busy, err, note string
	ask             *question
	form            *loopForm
	// sent is the submitted form, reopened when what it asked for fails, and
	// draft the prompt of a new loop that was cancelled.
	sent  *loopForm
	draft string

	keys loopKeys
}

type loopKeys struct {
	Up, Down, Left, Right, Move        key.Binding
	PrevLoop, NextLoop                 key.Binding
	Rounds, Chat, Stop, Start, Resume  key.Binding
	Change, Delete, New, Back, OpenOne key.Binding
}

func newLoopKeys() loopKeys {
	bind := func(help, desc string, keys ...string) key.Binding {
		return key.NewBinding(key.WithKeys(keys...), key.WithHelp(help, desc))
	}
	return loopKeys{
		Up: bind("", "", "up", "k"), Down: bind("", "", "down", "j"),
		Left: bind("", "", "left", "h"), Right: bind("", "", "right", "l"),
		Move:     bind("arrows", "move between agents", "up"),
		PrevLoop: bind("[ / ]", "previous / next loop", "["), NextLoop: bind("", "", "]"),
		Rounds:  bind("enter", "rounds", "enter"),
		OpenOne: bind("enter", "whole chat", "enter"),
		Chat:    bind("v", "whole chat", "v"),
		Stop:    bind("x", "stop", "x"),
		Start:   bind("r", "start again", "r"),
		Resume:  bind("r", "resume", "r"),
		Change:  bind("e", "change", "e"),
		Delete:  bind("d", "delete", "d"),
		New:     bind("n", "new", "n"),
		Back:    bind("esc", "back", "esc"),
	}
}

func newLoopScreen(t *Theme) *loopScreen {
	wd, _ := os.Getwd()
	home, _ := config.UserHome()
	return &loopScreen{t: t, spin: newSpinner(t), workDir: wd, home: home, now: time.Now, keys: newLoopKeys()}
}

func (s *loopScreen) ID() ScreenID { return ScreenLoop }

// Capturing covers the question too: its letters must not reach the root.
func (s *loopScreen) Capturing() bool { return s.form != nil || s.ask != nil }

func (s *loopScreen) Keys() []key.Binding {
	k := s.keys
	switch {
	case s.form != nil:
		return s.form.keys()
	case s.ask != nil:
		return s.ask.keys()
	}
	v, ok := s.selected()
	if !ok {
		return []key.Binding{k.New}
	}
	act := []key.Binding{k.Resume, k.Delete}
	if v.Running {
		act = []key.Binding{k.Stop, k.Change}
		if again := s.againSays(v); again != "" {
			k.Start.SetHelp("r", again)
			act = []key.Binding{k.Start, k.Stop}
		}
	}
	if s.inRounds {
		keys := []key.Binding{k.Back, k.OpenOne}
		if s.width >= minSplit {
			keys = append(keys, scrollAnswer)
		}
		return append(keys, act...)
	}
	return append(append([]key.Binding{k.Rounds, k.Chat}, act...), k.New)
}

// helpKeys is every key the screen has, whatever is selected.
func (s *loopScreen) helpKeys() []key.Binding {
	k := s.keys
	say := func(k key.Binding, desc string) key.Binding {
		k.SetHelp(k.Help().Key, desc)
		return k
	}
	return []key.Binding{
		k.Move, k.PrevLoop, say(k.Rounds, "rounds of the agent"), k.Chat, scrollAnswer, say(k.New, "new loop"),
		say(k.Change, "change prompt, end, agents"), say(k.Stop, "stop an agent or the loop"),
		say(k.Resume, "start an agent or loop again"), say(k.Delete, "delete an ended loop"), k.Back,
	}
}

func (s *loopScreen) Status() string {
	switch {
	case s.busy != "":
		return s.spin.View() + s.t.Dim.Render(" "+s.busy)
	case s.note != "":
		return s.t.Dim.Render(s.note)
	}
	running := loopsRunning(s.loops)
	switch {
	case running > 0:
		return s.t.Good.Render("● " + plural(running, "loop") + " running")
	case len(s.loops) > 0:
		return s.t.Dim.Render("no loop is running")
	}
	return ""
}

func loopsRunning(loops []loop.View) int {
	n := 0
	for _, v := range loops {
		if v.Running {
			n++
		}
	}
	return n
}

func (s *loopScreen) selected() (loop.View, bool) {
	if s.cursor < 0 || s.cursor >= len(s.loops) {
		return loop.View{}, false
	}
	return s.loops[s.cursor], true
}

// agents is how many panes a loop has: an agent added a moment ago has no
// status yet.
func agents(v loop.View) int { return min(len(v.Agents), len(v.Status.Agents)) }

func (s *loopScreen) selectedAgent(v loop.View) loop.Agent {
	if s.agent >= len(v.Agents) {
		return loop.Agent{}
	}
	return v.Agents[s.agent]
}

func (s *loopScreen) agentStatus(v loop.View) (loop.AgentStatus, bool) {
	if s.agent >= agents(v) {
		return loop.AgentStatus{}, false
	}
	return v.Status.Agents[s.agent], true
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
		at := slices.IndexFunc(msg.loops, func(v loop.View) bool { return v.ID == msg.of })
		if at < 0 && len(msg.loops) > 0 {
			at, msg.of = 0, msg.loops[0].ID
		}
		if at < 0 {
			return msg
		}
		rounds, err := readRounds(msg.of)
		msg.rounds, msg.err = rounds, errors.Join(msg.err, err)
		for i := range msg.loops[at].Agents {
			lines, err := readLoopLive(msg.of, i)
			msg.live, msg.err = append(msg.live, lines), errors.Join(msg.err, err)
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
		s.openForm(msg.loopOffer)

	case loopDoneMsg:
		return s, s.applyDone(msg)

	case loopUntakenMsg:
		s.busy = ""
		if msg.err != nil {
			s.err = msg.err.Error()
			return s, nil
		}
		s.askDelete(msg)

	case openChatMsg:
		if msg.back == ScreenLoop {
			s.busy = ""
			if msg.err != nil {
				s.err = msg.err.Error()
			}
		}

	case tea.MouseMsg:
		return s, s.mouse(tea.MouseEvent(msg))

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
	was, _ := s.selected()
	s.read, s.loops, s.of, s.rounds, s.live = true, msg.loops, msg.of, msg.rounds, msg.live
	if msg.err != nil {
		s.err = msg.err.Error()
	}
	if i := slices.IndexFunc(s.loops, func(v loop.View) bool { return v.ID == keep }); i >= 0 {
		s.cursor, s.next = i, ""
	}
	s.cursor = clampIndex(s.cursor, len(s.loops))
	v, ok := s.selected()
	if v.ID != was.ID {
		s.pickAgent(0)
	}
	s.agent = clampIndex(s.agent, agents(v))
	s.inRounds = s.inRounds && ok
	if s.form != nil {
		s.form.changed() // the clock in it moves on
	}
	if v.Running {
		return s.readCmd(loopEvery)
	}
	return s.readCmd(loopEveryIdle)
}

func (s *loopScreen) applyDone(msg loopDoneMsg) tea.Cmd {
	s.busy = ""
	sent := s.sent
	s.sent = nil
	if msg.err != nil {
		if s.err = msg.err.Error(); sent != nil {
			s.form, s.err = sent, ""
			s.form.err = msg.err.Error()
		}
		return s.readCmd(0)
	}
	if sent != nil && sent.of == nil {
		s.draft = ""
	}
	s.note, s.next = msg.note, msg.id
	return s.readCmd(0)
}

// pickAgent selects an agent and leaves the rounds of the one before.
func (s *loopScreen) pickAgent(i int) {
	s.agent, s.inRounds, s.round, s.answer = i, false, 0, scroller{}
}

func (s *loopScreen) pickLoop(i int) tea.Cmd {
	if i = clampIndex(i, len(s.loops)); i == s.cursor {
		return nil
	}
	s.cursor, s.next = i, ""
	s.pickAgent(0)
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
		return nil
	}
	s.err, s.note = "", ""
	k := s.keys
	switch {
	case key.Matches(msg, k.PrevLoop):
		return s.pickLoop(s.cursor - 1)
	case key.Matches(msg, k.NextLoop):
		return s.pickLoop(s.cursor + 1)
	case s.busy == "" && key.Matches(msg, k.New):
		return s.loadForm(nil, false)
	}
	v, ok := s.selected()
	if !ok {
		return nil
	}
	if s.inRounds {
		if s.moveInRounds(msg) {
			return nil
		}
		if key.Matches(msg, k.Back) {
			s.inRounds = false
			return nil
		}
	} else if s.moveOnBoard(msg, v) {
		return nil
	}
	if s.busy != "" {
		return nil
	}
	switch {
	case key.Matches(msg, k.Chat), s.inRounds && key.Matches(msg, k.OpenOne):
		return s.openChat(v)
	case key.Matches(msg, k.Rounds):
		s.inRounds, s.round, s.answer = true, 0, scroller{}
	case key.Matches(msg, k.Stop):
		s.askStop(v)
	case key.Matches(msg, k.Start):
		return s.startAgain(v)
	case key.Matches(msg, k.Change):
		return s.loadForm(&v, false)
	case key.Matches(msg, k.Delete):
		return s.askUntaken(v)
	}
	return nil
}

// run shows what is going on until cmd's message lands.
func (s *loopScreen) run(busy string, cmd tea.Cmd) tea.Cmd {
	s.busy = busy
	return tea.Batch(s.spin.Tick, cmd)
}

// act does something to a loop.
func (s *loopScreen) act(busy, id, note string, do func(context.Context) error) tea.Cmd {
	return s.run(busy, s.tracked(func(ctx context.Context) loopDoneMsg {
		return loopDoneMsg{id: id, note: note, err: do(ctx)}
	}))
}

// tracked makes leaving swrm wait for do, or half of it would stay behind.
func (s *loopScreen) tracked(do func(context.Context) loopDoneMsg) tea.Cmd {
	return s.bg.track(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), syncLimit)
		defer cancel()
		return do(ctx)
	})
}

// askStop asks what to stop and when. What has ended already is not offered.
func (s *loopScreen) askStop(v loop.View) {
	if !v.Running {
		s.note = v.ID + " does not run"
		return
	}
	whole := func(afterRound bool, note string) func() tea.Cmd {
		return func() tea.Cmd {
			return s.act("stopping "+v.ID+"…", v.ID, v.ID+note, func(ctx context.Context) error { return stopLoop(ctx, v.ID, afterRound) })
		}
	}
	left := 0
	for _, a := range v.Status.Agents {
		if a.State != loop.Ended {
			left++
		}
	}
	stopped, ends := whole(false, " stopped"), whole(true, " ends after the running rounds")
	if st, ok := s.agentStatus(v); left < 2 || !ok || st.State == loop.Ended {
		s.ask = &question{title: "stop the loop?", answers: []answer{
			{key: "y", label: "now", about: "a running round ends unfinished", do: stopped},
			{key: "a", label: "after", about: "a running round finishes, no new one starts", do: ends},
			{key: "n", label: "no", about: "it goes on"},
		}}
		return
	}
	name := s.selectedAgent(v).Name
	one := func(afterRound bool, note string) func() tea.Cmd {
		return func() tea.Cmd {
			return s.act("stopping "+name+"…", v.ID, name+note, func(ctx context.Context) error {
				return stopLoopAgent(ctx, v.ID, name, afterRound)
			})
		}
	}
	s.ask = &question{title: "stop what?", answers: []answer{
		{key: "y", label: "now", about: name + " stops and its round ends unfinished", do: one(false, " stopped")},
		{key: "a", label: "after", about: name + " stops once its round is done", do: one(true, " ends after its round")},
		{key: "l", label: "loop", about: "the whole loop stops now", do: stopped},
		{key: "e", label: "end", about: "the whole loop stops once the running rounds are done", do: ends},
		{key: "n", label: "no", about: "nothing stops"},
	}}
}

// againSays is what r does with the selected agent of a running loop, "" for
// nothing.
func (s *loopScreen) againSays(v loop.View) string {
	st, ok := s.agentStatus(v)
	switch {
	case !ok:
		return ""
	case st.State == loop.Ended:
		return "start again"
	case s.selectedAgent(v).Stop != "":
		return "keep going"
	case st.State == loop.Waiting && !st.Until.IsZero():
		return "start now"
	}
	return ""
}

// startAgain puts the selected agent back to work, or resumes an ended loop.
func (s *loopScreen) startAgain(v loop.View) tea.Cmd {
	if !v.Running {
		return s.loadForm(&v, true)
	}
	a, note := s.selectedAgent(v), ""
	switch s.againSays(v) {
	case "":
		s.note = a.Name + " is working already"
		return nil
	case "keep going":
		note = a.Name + " goes on"
	default:
		note = a.Name + " starts again"
	}
	return s.act("starting "+a.Name+"…", v.ID, note, func(ctx context.Context) error { return startLoopAgent(ctx, v.ID, a.Name) })
}

func (s *loopScreen) askUntaken(v loop.View) tea.Cmd {
	if v.Running {
		s.note = v.ID + " is running; x stops it first"
		return nil
	}
	return s.run("looking for work nobody took…", func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), syncLimit)
		defer cancel()
		left, err := untakenOfLoop(ctx, v.ID)
		return loopUntakenMsg{id: v.ID, agents: left, err: err}
	})
}

func (s *loopScreen) askDelete(msg loopUntakenMsg) {
	i := slices.IndexFunc(s.loops, func(v loop.View) bool { return v.ID == msg.id })
	if i < 0 {
		return
	}
	goes := "its rounds are forgotten; the conversations stay"
	if s.loops[i].Race != "" {
		goes = "its worktrees, their branches and the list of rounds go; the conversations stay"
	}
	lines := []string{goes}
	if len(msg.agents) > 0 {
		lines = append(lines, "you have not taken the work of "+strings.Join(msg.agents, ", ")+" yet: swrm race diff "+cmp.Or(s.loops[i].Race, msg.id)+" <agent> shows it")
	}
	s.ask = yesNo("delete "+msg.id+"?", func() tea.Cmd {
		return s.act("deleting "+msg.id+"…", "", msg.id+" deleted", func(ctx context.Context) error { return removeLoop(ctx, msg.id, true) })
	}, lines...)
}

// openChat opens the conversation of the selected round, or on the board of the
// latest one, with the agent's other rounds a step away.
func (s *loopScreen) openChat(v loop.View) tea.Cmd {
	rounds := s.agentRounds(v)
	at := 0
	if s.inRounds {
		at = s.roundIndex(rounds)
	}
	var keys []string
	open := -1
	for i, r := range rounds {
		if r.Session != "" && !slices.Contains(keys, r.Session) {
			keys = append(keys, r.Session)
		}
		if i == at {
			open = slices.Index(keys, r.Session)
		}
	}
	if len(rounds) > 0 && open < 0 && !s.inRounds && len(keys) > 0 {
		open = 0 // the running round has not opened its conversation yet
	}
	if open < 0 {
		s.note = "this round has no conversation"
		return nil
	}
	return s.run("opening the conversation…", findChat(readerTour{keys: keys, at: open, back: ScreenLoop}))
}

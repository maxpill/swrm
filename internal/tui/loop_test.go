// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/loop"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/session"
)

func loopAgent(name, cli, profile string) loop.Agent {
	return loop.Agent{Name: name, CLI: cli, Profile: profile, Dir: "/Users/test/.config/swrm/race/find-one-slow-test/" + name}
}

// fixtureLoops are one that runs, one that was cut off and one that ended.
func fixtureLoops() []loop.View {
	now := fixtureTime
	return []loop.View{
		{Running: true, Loop: loop.Loop{
			ID: "find-one-slow-test", Dir: "/Users/test/acme/api", Race: "find-one-slow-test", Awake: true,
			Prompt:  "Find one slow test and make it faster.\nKeep what it checks.\n\nRun the package's tests before you finish, then commit with a message that names the test and both times.",
			Agents:  []loop.Agent{loopAgent("claude@work", "claude", "work"), loopAgent("claude@work-2", "claude", "work"), loopAgent("codex", "codex", "standard")},
			Started: now.Add(-3 * time.Hour), Until: now.Add(19 * time.Hour),
		}, Status: loop.Status{PID: 4242, Agents: []loop.AgentStatus{
			{State: loop.Working, Round: 12, OK: 11, Failed: 1, Profile: "work", Since: now.Add(-192 * time.Second), Changes: &race.Changes{Files: 4, Added: 212, Removed: 40}},
			{State: loop.Working, Round: 9, OK: 9, Profile: "spare", Since: now.Add(-9 * time.Minute), Changes: &race.Changes{Files: 1, Added: 8, Removed: 130}},
			{State: loop.Waiting, Round: 4, OK: 4, Profile: "standard", Until: now.Add(2 * time.Hour), Note: "session at 96% of the plan", Changes: &race.Changes{}},
		}}},
		{Loop: loop.Loop{ID: "read-the-docs", Prompt: "Read the docs", Dir: "/Users/test/docs", Agents: []loop.Agent{loopAgent("codex", "codex", "standard")}, Started: now.Add(-26 * time.Hour)},
			Status: loop.Status{Agents: []loop.AgentStatus{{State: loop.Working, Round: 2, OK: 2, Profile: "standard"}}}},
		{Loop: loop.Loop{ID: "tidy", Prompt: "Tidy up", Dir: "/Users/test/docs", Rounds: 1, Agents: []loop.Agent{loopAgent("codex", "codex", "standard")}, Started: now.Add(-50 * time.Hour)},
			Status: loop.Status{Ended: now.Add(-49 * time.Hour), Agents: []loop.AgentStatus{{State: loop.Ended, Round: 1, OK: 1, Profile: "standard", Note: "did its 1 round"}}}},
	}
}

func fixtureRounds() []loop.Round {
	now := fixtureTime
	return []loop.Round{
		{Agent: "codex", N: 4, Profile: "standard", Session: "codex/four", Started: now.Add(-80 * time.Minute), Took: 9 * time.Minute, Answer: "Nothing slow is left in this package.\n\nSWRM_LOOP_DONE"},
		{Agent: "claude@work", N: 10, Profile: "work", Session: "claude/ten", Started: now.Add(-70 * time.Minute), Took: 90 * time.Second, Error: loop.StoppedRound},
		{Agent: "claude@work", N: 11, Profile: "work", Session: "claude/eleven", Started: now.Add(-40 * time.Minute), Took: 12 * time.Minute, Error: "Claude Code: API Error: 529 overloaded"},
		{Agent: "claude@work", N: 12, Profile: "spare", Session: "claude/twelve", Started: now.Add(-20 * time.Minute), Took: 16 * time.Minute,
			Answer: "**I looked at the five slowest tests.**\n\n- `TestSyncTwice` slept two seconds for a watcher that is already closed.\n- It waits on the channel now.\n\nThe test takes 0.04 s instead of 2.1 s. All tests of the package pass."},
	}
}

func fixtureLoopLive() [][]loop.Line {
	call := func(name, summary string, files ...string) loop.Line {
		return loop.Line{Call: &loop.Call{Name: name, Summary: summary, Files: files}}
	}
	edit := call("Edit", "", "/Users/test/.config/swrm/race/find-one-slow-test/claude@work/store/watch_test.go")
	edit.Call.Added, edit.Call.Removed = 6, 9
	return [][]loop.Line{
		{
			{Text: "I'll time every test first, then take the slowest."},
			call("Bash", "go test -json ./... | go run ./tools/slowest"),
			call("Read", "", "/Users/test/.config/swrm/race/find-one-slow-test/claude@work/store/watch_test.go"),
			edit,
			call("Bash", "go test ./internal/store"),
			{Text: "`TestWatch` no longer sleeps. The slowest one is **TestRetry** now, 6 s."},
			call("Bash", "go test ./..."),
		},
		{call("exec_command", "rg -n 'time.Sleep' --glob '*_test.go'"), {Text: "Two cases overlap. I'll merge them and keep both names in the table."}},
		nil,
	}
}

func fixtureLoopScreen(t *testing.T, width int) *loopScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newLoopScreen(NewTheme())
	s.now = func() time.Time { return fixtureTime }
	s.home, s.workDir, s.width, s.height = "/Users/test", "/Users/test/acme/api", width, testHeight
	s.registry = allAdapters(t)
	s.Update(loopsMsg{gen: s.gen, loops: fixtureLoops(), of: "find-one-slow-test", rounds: fixtureRounds(), live: fixtureLoopLive()})
	return s
}

// crowd makes the first loop one of n agents that work.
func crowd(s *loopScreen, n int) {
	v := &s.loops[0]
	line := s.live[0]
	v.Agents, v.Status.Agents, s.live = nil, nil, nil
	for i := range n {
		cli := []string{"claude", "codex"}[i%2]
		v.Agents = append(v.Agents, loopAgent(fmt.Sprintf("%s-%d", cli, i+1), cli, "standard"))
		v.Status.Agents = append(v.Status.Agents, loop.AgentStatus{State: loop.Working, Round: i, OK: i, Profile: "standard", Since: fixtureTime.Add(-time.Minute)})
		s.live = append(s.live, line)
	}
}

func TestGoldenLoops(t *testing.T) {
	const ultra = 200
	for name, tc := range map[string]struct {
		width int
		set   func(s *loopScreen)
	}{
		"board 80":    {narrowWidth, func(*loopScreen) {}},
		"board 120":   {wideWidth, func(*loopScreen) {}},
		"board 200":   {ultra, func(*loopScreen) {}},
		"one agent":   {wideWidth, func(s *loopScreen) { crowd(s, 1) }},
		"two agents":  {wideWidth, func(s *loopScreen) { crowd(s, 2) }},
		"eight 80":    {narrowWidth, func(s *loopScreen) { crowd(s, 8); s.agent = 4 }},
		"eight 120":   {wideWidth, func(s *loopScreen) { crowd(s, 8) }},
		"eight 200":   {ultra, func(s *loopScreen) { crowd(s, 8); s.agent = 7 }},
		"rounds":      {wideWidth, func(s *loopScreen) { loopType(s, "enter", "down") }},
		"rounds 80":   {narrowWidth, func(s *loopScreen) { loopType(s, "enter") }},
		"round now":   {wideWidth, func(s *loopScreen) { loopType(s, "enter") }},
		"interrupted": {wideWidth, func(s *loopScreen) { s.cursor = 1 }},
		"ended":       {wideWidth, func(s *loopScreen) { s.cursor, s.of, s.rounds[0].N = 2, "tidy", 1 }},
		"stop":        {wideWidth, func(s *loopScreen) { loopType(s, "x") }},
		"stop loop":   {wideWidth, func(s *loopScreen) { crowd(s, 1); loopType(s, "x") }},
		"delete": {wideWidth, func(s *loopScreen) {
			s.loops[2].Race, s.cursor = "tidy", 2
			s.Update(loopUntakenMsg{id: "tidy", agents: []string{"codex"}})
		}},
		"empty": {narrowWidth, func(s *loopScreen) { s.loops = nil }},
		"form": {narrowWidth, func(s *loopScreen) {
			s.loops = nil
			s.Update(fixtureLoopForm())
			loopType(s, "Find one slow test.", "enter", "Make it faster.", "down", "down", "2", "down", "down", "1", "down", "07:00")
		}},
		"form open": {wideWidth, func(s *loopScreen) {
			s.Update(fixtureLoopForm())
			s.form.focusField(s.form.at("more"))
			loopType(s, " ", "down")
		}},
		"form change": {wideWidth, func(s *loopScreen) {
			s.Update(changeForm(s, 0, false))
			loopType(s, "Then stop. ")
			s.form.focusField(s.form.at("codex"))
			loopType(s, "right")
		}},
		"form resume": {wideWidth, func(s *loopScreen) { s.Update(changeForm(s, 1, true)) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := fixtureLoopScreen(t, tc.width)
			tc.set(s)
			golden.RequireEqual(t, []byte(s.View(frameOf(tc.width))))
		})
	}
}

// loopType sends keys by name and anything else as text.
func loopType(s *loopScreen, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		cmd = s.updateKey(keyMsg(k))
	}
	return cmd
}

// loopSettle runs what the screen starts until it waits for the user, and
// leaves out the clocks: the spinner and the next read.
func loopSettle(s *loopScreen, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			loopSettle(s, c)
		}
	case loopsMsg:
		s.Update(msg)
	case loopFormMsg, loopDoneMsg, loopUntakenMsg, openChatMsg:
		_, next := s.Update(msg)
		loopSettle(s, next)
	}
}

// fakeLoops replaces the loops on this machine for one test and records what is
// done to them.
func fakeLoops(t *testing.T, start func(loop.Options) error) *[]string {
	t.Helper()
	oldRead, oldRounds, oldLive, oldStart, oldStop := readLoops, readRounds, readLoopLive, startLoop, stopLoop
	oldResume, oldChange, oldStopOne, oldStartOne, oldUntaken, oldRemove := resumeLoop, changeLoop, stopLoopAgent, startLoopAgent, untakenOfLoop, removeLoop
	t.Cleanup(func() {
		readLoops, readRounds, readLoopLive, startLoop, stopLoop = oldRead, oldRounds, oldLive, oldStart, oldStop
		resumeLoop, changeLoop, stopLoopAgent, startLoopAgent, untakenOfLoop, removeLoop = oldResume, oldChange, oldStopOne, oldStartOne, oldUntaken, oldRemove
	})
	did := new([]string)
	note := func(format string, args ...any) error {
		*did = append(*did, fmt.Sprintf(format, args...))
		return nil
	}
	all := fixtureLoops()
	readLoops = func() ([]loop.View, error) { return all, nil }
	readRounds = func(string) ([]loop.Round, error) { return fixtureRounds(), nil }
	readLoopLive = func(string, int) ([]loop.Line, error) { return nil, nil }
	startLoop = func(_ context.Context, o loop.Options, note func(string)) (loop.Loop, error) {
		if err := start(o); err != nil {
			return loop.Loop{}, err
		}
		note("uncommitted changes stay out")
		l := loop.Loop{ID: "new-one", Prompt: o.Prompt, Started: fixtureTime}
		all = append(all, loop.View{Loop: l, Running: true})
		return l, nil
	}
	stopLoop = func(_ context.Context, id string, after bool) error { return note("stop %s after=%v", id, after) }
	stopLoopAgent = func(_ context.Context, id, name string, after bool) error {
		return note("stop %s of %s after=%v", name, id, after)
	}
	startLoopAgent = func(_ context.Context, id, name string) error { return note("start %s of %s", name, id) }
	resumeLoop = func(_ context.Context, id string, until time.Time, names ...string) (loop.Loop, error) {
		return loop.Loop{ID: id}, note("resume %s until %s with %v", id, clockOf(until, fixtureTime), names)
	}
	changeLoop = func(_ context.Context, id string, set func(*loop.Loop), add []loop.Want) (loop.View, error) {
		v := loop.View{Running: true}
		for _, l := range all {
			if l.ID == id {
				v = l
			}
		}
		set(&v.Loop)
		return v, note("change %s to %q until %s, same chat %v, add %v", id, v.Prompt, clockOf(v.Until, fixtureTime), v.SameChat, add)
	}
	untakenOfLoop = func(context.Context, string) ([]string, error) { return []string{"codex"}, nil }
	removeLoop = func(_ context.Context, id string, force bool) error {
		all = all[:len(all)-1]
		return note("remove %s force=%v", id, force)
	}
	return did
}

func wantDid(t *testing.T, did *[]string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(*did, want) {
		t.Errorf("did\n%s\nwant\n%s", strings.Join(*did, "\n"), strings.Join(want, "\n"))
	}
	*did = nil
}

func TestStoppingAsksWhatAndWhen(t *testing.T) {
	did := fakeLoops(t, nil)
	s := fixtureLoopScreen(t, wideWidth)
	loopSettle(s, loopType(s, "right", "x", "n"))
	loopSettle(s, loopType(s, "x", "a"))
	loopSettle(s, loopType(s, "x", "y"))
	loopSettle(s, loopType(s, "x", "l"))
	loopSettle(s, loopType(s, "x", "e"))
	wantDid(t, did,
		"stop claude@work-2 of find-one-slow-test after=true", "stop claude@work-2 of find-one-slow-test after=false",
		"stop find-one-slow-test after=false", "stop find-one-slow-test after=true")

	// Only one agent is left, so the question is about the loop.
	s.loops[0].Status.Agents[0].State, s.loops[0].Status.Agents[2].State = loop.Ended, loop.Ended
	loopSettle(s, loopType(s, "x", "y"))
	wantDid(t, did, "stop find-one-slow-test after=false")
	loopSettle(s, loopType(s, "]"))
	if loopType(s, "x"); s.ask != nil {
		t.Error("x asks to stop a loop that does not run")
	}
}

func TestStartingAnAgentAgain(t *testing.T) {
	did := fakeLoops(t, nil)
	s := fixtureLoopScreen(t, wideWidth)
	if loopSettle(s, loopType(s, "r")); !strings.Contains(s.note, "working already") {
		t.Errorf("note %q", s.note)
	}
	s.loops[0].Agents[0].Stop = loop.StopAfterRound
	loopSettle(s, loopType(s, "r"))
	loopSettle(s, loopType(s, "down", "r"))
	wantDid(t, did, "start claude@work of find-one-slow-test", "start codex of find-one-slow-test")
}

func TestDeletingALoopNamesTheWorkItLoses(t *testing.T) {
	did := fakeLoops(t, nil)
	s := fixtureLoopScreen(t, wideWidth)
	if loopSettle(s, loopType(s, "d")); s.ask != nil || !strings.Contains(s.note, "stops it first") {
		t.Fatalf("a running loop: note %q", s.note)
	}
	loopSettle(s, loopType(s, "]", "]"))
	loopSettle(s, loopType(s, "d"))
	if s.ask == nil || !strings.Contains(strings.Join(s.ask.lines, " "), "the work of codex") {
		t.Fatalf("asked %+v", s.ask)
	}
	loopSettle(s, loopType(s, "y"))
	wantDid(t, did, "remove tidy force=true")
	if v, ok := s.selected(); !ok || v.ID != "read-the-docs" || s.note != "tidy deleted" {
		t.Errorf("%q is selected, note %q", v.ID, s.note)
	}
}

func TestAnOldReadIsDropped(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	if _, cmd := s.Update(loopsMsg{gen: s.gen - 1}); cmd != nil || len(s.loops) == 0 {
		t.Error("a read that was replaced still counts")
	}
}

func TestAReadKeepsTheSelection(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	loopType(s, "right", "enter")
	loops := fixtureLoops()
	loops[0], loops[1] = loops[1], loops[0]
	s.Update(loopsMsg{gen: s.gen, loops: loops, of: "find-one-slow-test"})
	if v, _ := s.selected(); v.ID != "find-one-slow-test" || s.agent != 1 || !s.inRounds {
		t.Errorf("%s, agent %d, rounds %v", v.ID, s.agent, s.inRounds)
	}
	s.Update(loopsMsg{gen: s.gen, loops: loops[:1], of: "read-the-docs"})
	if v, _ := s.selected(); v.ID != "read-the-docs" || s.agent != 0 || s.inRounds {
		t.Errorf("after it is gone: %s, agent %d, rounds %v", v.ID, s.agent, s.inRounds)
	}
}

func TestARoundKeepsItsPlaceWhenItEnds(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	loopType(s, "enter", "down", "up")
	v, _ := s.selected()
	if rounds := s.agentRounds(v); rounds[s.roundIndex(rounds)].N != 13 || !roundRuns(rounds[0]) {
		t.Fatalf("round %d is selected", rounds[s.roundIndex(rounds)].N)
	}
	loops := fixtureLoops()
	loops[0].Status.Agents[0].Round = 13
	s.Update(loopsMsg{gen: s.gen, loops: loops, of: v.ID, rounds: append(fixtureRounds(), loop.Round{Agent: "claude@work", N: 13, Took: time.Minute, Answer: "Done."})})
	v, _ = s.selected()
	if rounds := s.agentRounds(v); s.roundIndex(rounds) != 1 || rounds[1].Answer != "Done." {
		t.Errorf("the selection moved to round %d", rounds[s.roundIndex(rounds)].N)
	}
}

func TestTheConversationsOfAnAgentOpenAsATour(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	s.loops[0].Status.Agents[0].Session = "claude/thirteen"
	tour := func(keys ...string) (readerTour, bool) {
		t.Helper()
		cmd := loopType(s, keys...)
		if cmd == nil {
			return readerTour{}, false
		}
		s.busy = ""
		for _, c := range cmd().(tea.BatchMsg) {
			if msg, ok := c().(openChatMsg); ok {
				return msg.readerTour, true
			}
		}
		return readerTour{}, false
	}
	all := []string{"claude/thirteen", "claude/twelve", "claude/eleven", "claude/ten"}
	if got, ok := tour("v"); !ok || !reflect.DeepEqual(got, readerTour{keys: all, back: ScreenLoop}) {
		t.Errorf("from the board: %+v", got)
	}
	if got, ok := tour("enter", "down", "down", "enter"); !ok || got.at != 2 || !reflect.DeepEqual(got.keys, all) {
		t.Errorf("from the rounds: %+v", got)
	}
	// Every round of one conversation is one stop.
	for i := range s.rounds {
		s.rounds[i].Session = "claude/thirteen"
	}
	if got, ok := tour("enter"); !ok || got.at != 0 || len(got.keys) != 1 {
		t.Errorf("one conversation: %+v", got)
	}
	s.rounds, s.loops[0].Status.Agents[0].Session = nil, ""
	if _, ok := tour("esc", "v"); ok || !strings.Contains(s.note, "no conversation") {
		t.Errorf("note %q", s.note)
	}
}

func TestTheReaderGoesBackToTheLoop(t *testing.T) {
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Register(fakeConvAdapter{})
	r := newTestRoot(t)
	r.active = ScreenLoop
	sess := adapter.Session{CLI: "fakeconv", ID: "a", SourcePath: "/w/a.jsonl"}
	if err := (&session.Cache{Version: session.CacheVersion, Sessions: []adapter.Session{sess}}).Save(config.SessionCachePath()); err != nil {
		t.Fatal(err)
	}
	r.Update(findChat(readerTour{keys: []string{"fakeconv/a", "fakeconv/b"}, back: ScreenLoop})())
	s := r.screens[ScreenSessions].(*sessionsScreen)
	if r.active != ScreenSessions || s.reader == nil || s.tour == nil {
		t.Fatal("the reader did not open")
	}
	if keys := s.Keys(); len(keys) > 7 || !slices.ContainsFunc(keys, func(k key.Binding) bool { return k.Help().Key == "J/K" }) {
		t.Errorf("the footer does not name the step to another round: %d keys", len(keys))
	}
	if cmd := s.stepReader(-1); cmd != nil || !strings.Contains(s.reader.note, "no more rounds") {
		t.Errorf("before the first: note %q", s.reader.note)
	}
	msg, ok := s.stepReader(1)().(openChatMsg)
	if !ok || msg.at != 1 {
		t.Fatalf("a step gave %+v", msg)
	}
	if r.Update(msg); s.reader.note == "" || s.reader.sess.ID != sess.ID {
		t.Error("a conversation that is not there closed the one that is open")
	}
	_, cmd := r.Update(keyMsg("esc"))
	if s.reader != nil || s.tour != nil {
		t.Fatal("esc left the reader open")
	}
	if r.Update(cmd()); r.active != ScreenLoop {
		t.Errorf("esc went to screen %d", r.active)
	}
}

func TestADotTellsThatALoopRuns(t *testing.T) {
	r := newTestRoot(t)
	r.width, r.height = narrowWidth, testHeight
	head := func() string { return strings.Split(ansi.Strip(r.View()), "\n")[0] }
	if strings.Contains(head(), "loop ●") {
		t.Fatal("a dot with nothing running")
	}
	if r.Update(loopPulseMsg{running: true}); !strings.Contains(head(), "loop ●") {
		t.Errorf("no dot: %q", head())
	}
	if r.Update(loopsMsg{gen: -1, loops: fixtureLoops()[1:]}); strings.Contains(head(), "loop ●") {
		t.Error("the dot stays after the last loop ended")
	}
}

func TestAFailedReadSaysSo(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	s.Update(loopsMsg{gen: s.gen, loops: fixtureLoops(), err: errors.New("state is gone")})
	if view := ansi.Strip(s.View(frameOf(wideWidth))); !strings.Contains(view, "state is gone") {
		t.Error("the error is not on screen")
	}
}

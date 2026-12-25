// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/maxpill/swrm/internal/loop"
)

// fixtureLoops are one that runs, one that was cut off and one that ended.
func fixtureLoops() []loop.View {
	now := fixtureTime
	agent := func(name, cli, profile string) loop.Agent {
		return loop.Agent{Name: name, CLI: cli, Profile: profile, Dir: "/Users/test/acme/api"}
	}
	return []loop.View{
		{Running: true, Loop: loop.Loop{
			ID: "find-one-slow-test", Dir: "/Users/test/acme/api", Race: "find-one-slow-test", Awake: true,
			Prompt:  "Find one slow test and make it faster.\nKeep what it checks.\n\nRun the package's tests before you finish, then commit with a message that names the test and both times.",
			Agents:  []loop.Agent{agent("claude@work", "claude", "work"), agent("claude@work-2", "claude", "work"), agent("codex", "codex", "standard")},
			Started: now.Add(-3 * time.Hour), Until: now.Add(19 * time.Hour),
		}, Status: loop.Status{PID: 4242, Agents: []loop.AgentStatus{
			{State: loop.Working, Round: 12, OK: 11, Failed: 1, Since: now.Add(-192 * time.Second), Note: "Bash go test ./internal/store"},
			{State: loop.Waiting, Round: 9, OK: 9, Until: now.Add(2 * time.Hour), Note: "claude@work: session at 96% of the plan"},
			{State: loop.Ended, Round: 4, OK: 4, Note: "says it is done"},
		}}},
		{Loop: loop.Loop{ID: "read-the-docs", Prompt: "Read the docs", Dir: "/Users/test/docs", Agents: []loop.Agent{agent("codex", "codex", "standard")}, Started: now.Add(-26 * time.Hour)},
			Status: loop.Status{Agents: []loop.AgentStatus{{State: loop.Working, Round: 2, OK: 2}}}},
		{Loop: loop.Loop{ID: "tidy", Prompt: "Tidy up", Dir: "/Users/test/docs", Rounds: 1, Agents: []loop.Agent{agent("codex", "codex", "standard")}, Started: now.Add(-50 * time.Hour)},
			Status: loop.Status{Ended: now.Add(-49 * time.Hour), Agents: []loop.AgentStatus{{State: loop.Ended, Round: 1, OK: 1, Note: "did its 1 round"}}}},
	}
}

func fixtureRounds() []loop.Round {
	now := fixtureTime
	return []loop.Round{
		{Agent: "codex", N: 4, Started: now.Add(-80 * time.Minute), Took: 9 * time.Minute, Answer: "Nothing slow is left.\n\nSWRM_LOOP_DONE"},
		{Agent: "claude@work", N: 11, Started: now.Add(-40 * time.Minute), Took: 12 * time.Minute, Error: "Claude Code: API Error: 529 overloaded"},
		{Agent: "claude@work", N: 12, Started: now.Add(-20 * time.Minute), Took: 16 * time.Minute,
			Answer: "I looked at the five slowest tests.\n\n- `TestSyncTwice` slept two seconds for a watcher that is already closed.\n- It waits on the channel now.\n\nThe test takes 0.04 s instead of 2.1 s. All tests of the package pass."},
	}
}

func fixtureLoopScreen(t *testing.T, width int) *loopScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newLoopScreen(NewTheme())
	s.now = func() time.Time { return fixtureTime }
	s.home, s.workDir, s.width, s.height = "/Users/test", "/Users/test/acme/api", width, testHeight
	s.registry = allAdapters(t)
	s.Update(loopsMsg{gen: s.gen, loops: fixtureLoops(), of: "find-one-slow-test", rounds: fixtureRounds()})
	return s
}

func fixtureLoopForm() loopFormMsg {
	return loopFormMsg{awake: true, targets: []loopTarget{
		{cli: "claude", label: "claude", note: "week 12% · resets Sat 11:00"},
		{cli: "claude", profile: "work", label: "claude@work", note: "week 64% · resets Sat 11:00"},
		{cli: "codex", label: "codex"},
	}}
}

func TestGoldenLoops(t *testing.T) {
	for name, tc := range map[string]struct {
		width int
		set   func(s *loopScreen)
	}{
		"narrow":      {narrowWidth, func(*loopScreen) {}},
		"wide":        {wideWidth, func(*loopScreen) {}},
		"details":     {wideWidth, func(s *loopScreen) { s.open = true }},
		"interrupted": {wideWidth, func(s *loopScreen) { s.cursor = 1 }},
		"stop":        {wideWidth, func(s *loopScreen) { s.askStop(s.loops[0]) }},
		"empty":       {narrowWidth, func(s *loopScreen) { s.loops = nil }},
		"form": {narrowWidth, func(s *loopScreen) {
			s.Update(fixtureLoopForm())
			loopType(s, "Find one slow test.", "enter", "Make it faster.", "down", "down", "3")
		}},
		"warning": {narrowWidth, func(s *loopScreen) {
			s.applyCheck(loopCheckedMsg{warnings: []string{"the Mac runs on battery; plug it in for the night"}})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := fixtureLoopScreen(t, tc.width)
			tc.set(s)
			f := frameOf(tc.width)
			if s.open {
				f.Height = 40
			}
			golden.RequireEqual(t, []byte(s.View(f)))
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
	case loopFormMsg, loopCheckedMsg, loopStartedMsg, loopStoppedMsg:
		_, next := s.Update(msg)
		loopSettle(s, next)
	}
}

// fakeLoops replaces the loops on this machine for one test.
func fakeLoops(t *testing.T, warnings []string, start func(loop.Options) error) (stops *[]bool) {
	t.Helper()
	old := []any{readLoops, readRounds, startLoop, stopLoop, resumeLoop, loopPreflight}
	t.Cleanup(func() {
		readLoops, readRounds = old[0].(func() ([]loop.View, error)), old[1].(func(string) ([]loop.Round, error))
		startLoop = old[2].(func(context.Context, loop.Options, func(string)) (loop.Loop, error))
		stopLoop = old[3].(func(context.Context, string, bool) error)
		resumeLoop = old[4].(func(context.Context, string, time.Time) (loop.Loop, error))
		loopPreflight = old[5].(func(context.Context, string, []string) []string)
	})
	stops = new([]bool)
	all := fixtureLoops()
	readLoops = func() ([]loop.View, error) { return all, nil }
	readRounds = func(string) ([]loop.Round, error) { return nil, nil }
	startLoop = func(_ context.Context, o loop.Options, note func(string)) (loop.Loop, error) {
		if err := start(o); err != nil {
			return loop.Loop{}, err
		}
		note("uncommitted changes stay out")
		l := loop.Loop{ID: "new-one", Prompt: o.Prompt, Started: fixtureTime}
		all = append(all, loop.View{Loop: l, Running: true})
		return l, nil
	}
	stopLoop = func(_ context.Context, _ string, afterRound bool) error {
		*stops = append(*stops, afterRound)
		return nil
	}
	resumeLoop = func(_ context.Context, id string, _ time.Time) (loop.Loop, error) { return loop.Loop{ID: id}, nil }
	loopPreflight = func(context.Context, string, []string) []string { return warnings }
	return stops
}

func TestALoopStartsFromTheForm(t *testing.T) {
	var got []loop.Options
	fakeLoops(t, []string{"on battery"}, func(o loop.Options) error {
		got = append(got, o)
		if len(got) == 1 {
			return errors.New("the folder is busy")
		}
		return nil
	})
	s := fixtureLoopScreen(t, wideWidth)
	s.Update(fixtureLoopForm())
	loopSettle(s, loopType(s, "First line", "enter", "n quits nothing", "ctrl+s"))
	if s.form == nil || !strings.Contains(s.form.err, "at least one") {
		t.Fatal("a loop without agents left the form")
	}
	// Two of claude, one of claude@work, an end, no worktrees.
	loopSettle(s, loopType(s, "down", "2", "down", "right", "down", "down", "8h", "down", "right", "right", "ctrl+s"))
	if s.ask == nil || len(got) != 0 {
		t.Fatal("the warning did not stop for an answer")
	}
	loopSettle(s, loopType(s, "n"))
	if s.form == nil || s.form.Value(1) != "2" {
		t.Fatal("no to the warning lost the form")
	}
	loopSettle(s, loopType(s, "ctrl+s"))
	loopSettle(s, loopType(s, "y"))
	if s.form == nil || s.form.err != "the folder is busy" {
		t.Fatal("a failed start did not come back to the form with the reason")
	}
	loopSettle(s, loopType(s, "ctrl+s"))
	loopSettle(s, loopType(s, "y"))
	want := loop.Options{
		Prompt: "First line\nn quits nothing", Dir: "/Users/test/acme/api", Place: loop.Here, Awake: true, Until: fixtureTime.Add(8 * time.Hour),
		Agents: []loop.Want{{CLI: "claude", Count: 2}, {CLI: "claude", Profile: "work", Count: 1}},
	}
	if len(got) != 2 || !reflect.DeepEqual(got[1], want) {
		t.Errorf("started\n%+v\nwant\n%+v", got, want)
	}
	if v, _ := s.selected(); v.ID != "new-one" || s.form != nil || !strings.Contains(s.note, "uncommitted changes") {
		t.Errorf("after the start: %q selected, note %q", v.ID, s.note)
	}
}

func TestACancelledLoopKeepsItsPrompt(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	s.Update(fixtureLoopForm())
	loopType(s, "A long prompt", "esc")
	if s.form != nil {
		t.Fatal("esc left the form open")
	}
	s.Update(fixtureLoopForm())
	if got := s.form.Value(0); got != "A long prompt" {
		t.Errorf("the prompt came back as %q", got)
	}
}

func TestStoppingALoopAsksHow(t *testing.T) {
	stops := fakeLoops(t, nil, nil)
	s := fixtureLoopScreen(t, wideWidth)
	loopSettle(s, loopType(s, "x", "n"))
	loopSettle(s, loopType(s, "x", "a"))
	loopSettle(s, loopType(s, "x", "y"))
	if want := []bool{true, false}; !reflect.DeepEqual(*stops, want) {
		t.Errorf("stops after the round: %v, want %v", *stops, want)
	}
	loopSettle(s, loopType(s, "down"))
	if loopType(s, "x"); s.ask != nil {
		t.Error("x asks to stop a loop that does not run")
	}
	loopSettle(s, loopType(s, "r"))
	if s.err != "" || !strings.HasPrefix(s.note, "read-the-docs runs") {
		t.Errorf("resume: note %q, error %q", s.note, s.err)
	}
}

func TestLoopTargetsFollowADirectLaunch(t *testing.T) {
	var got []string
	for _, tg := range loopTargets(allAdapters(t), fixtureCLIs()[:2], fixtureTime) {
		got = append(got, tg.label+"="+tg.profile)
	}
	// work is bound to this folder and second is codex's default: both keep their failover.
	want := []string{"claude=standard", "claude@work=", "claude@spare=spare", "claude@qwen=qwen", "claude@glm=glm", "codex=standard", "codex@second="}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestAnOldReadIsDropped(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	if _, cmd := s.Update(loopsMsg{gen: s.gen - 1}); cmd != nil || len(s.loops) == 0 {
		t.Error("a read that was replaced still counts")
	}
}

func TestTheLoopFormFitsAShortTerminal(t *testing.T) {
	s := fixtureLoopScreen(t, narrowWidth)
	s.Update(fixtureLoopForm())
	s.form.err = "something is wrong"
	const height = 14
	for range s.form.fields {
		view := ansi.Strip(s.View(Frame{Width: narrowWidth, Height: height, T: s.t}))
		label := s.form.fields[s.form.focus].label
		if n := strings.Count(view, "\n") + 1; n > height {
			t.Fatalf("%s: %d rows in %d", label, n, height)
		}
		if !strings.Contains(view, "❯ "+label) || !strings.Contains(view, "something is wrong") {
			t.Errorf("%s or the error is out of view:\n%s", label, view)
		}
		s.form.focusField(s.form.focus + 1)
	}
}

func TestCountFieldTakesDigitsAndSteps(t *testing.T) {
	fld := countField("x", "", 0, 20)
	for _, step := range []struct {
		key  string
		want int
	}{{"1", 1}, {"2", 12}, {"9", 9}, {"right", 10}, {"left", 9}, {"backspace", 0}, {"left", 0}, {"2", 2}, {"0", 20}, {"right", 20}, {"z", 20}, {"15", 15}} {
		if fld.countKey(step.key, []rune(step.key)); fld.n != step.want {
			t.Errorf("after %q: %d, want %d", step.key, fld.n, step.want)
		}
	}
}

func TestALongPromptStaysInView(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	s.Update(fixtureLoopForm())
	text := strings.Repeat("Fix the oldest file first and write it down ", 6) + "THE-END"
	see := func(when string, want ...string) {
		t.Helper()
		view := strings.Join(strings.Fields(ansi.Strip(s.View(frameOf(wideWidth)))), " ")
		for _, w := range want {
			if !strings.Contains(view, w) {
				t.Errorf("%s: no %q in\n%s", when, w, ansi.Strip(s.View(frameOf(wideWidth))))
			}
		}
	}
	for word := range strings.FieldsSeq(text) {
		s.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(word)}) // as a terminal sends fast typing
		s.updateKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	}
	see("typed", "Fix the oldest", "THE-END")
	if s.form.focus != 0 || s.form.Value(0) != text {
		t.Fatalf("field %d holds %q", s.form.focus, s.form.Value(0))
	}
	loopType(s, "down")
	see("left", "Fix the oldest", "THE-END")
	s.form.focusField(0)
	loopType(s, strings.Repeat("\nmore", 20), "enter", "LAST")
	see("longer than the area", "LAST")
	s.Update(tea.WindowSizeMsg{Width: narrowWidth, Height: testHeight})
	see("narrowed", "LAST")
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/loop"
)

// Whatever the terminal, the panes never overlap or leave the board, and the
// selected one shows.
func TestTheBoardFitsEveryTerminal(t *testing.T) {
	for n := 1; n <= loop.MaxAgents; n++ {
		for _, width := range []int{40, 80, 100, 120, 163, 200, 300} {
			for _, height := range []int{1, 4, 9, 16, 27, 60} {
				for selected := range n {
					busy := make([]bool, n)
					for i := range busy {
						busy[i] = i%3 != 0
					}
					tiles, above, below := boardLayout(busy, selected, width, height)
					if len(tiles)+above+below != n {
						t.Fatalf("%d agents in %dx%d: %d shown, %d above, %d below", n, width, height, len(tiles), above, below)
					}
					seen := false
					for i, b := range tiles {
						seen = seen || b.agent == selected
						if b.x < 0 || b.x+b.w > width || b.h < 1 {
							t.Fatalf("%d agents in %dx%d: pane %+v", n, width, height, b)
						}
						if last := i == len(tiles)-1 || tiles[i+1].y != b.y; last && b.x+b.w != width {
							t.Fatalf("%d agents in %dx%d: the row of %+v ends early", n, width, height, b)
						} else if !last && tiles[i+1].x != b.x+b.w+tileSep {
							t.Fatalf("%d agents in %dx%d: %+v next to %+v", n, width, height, b, tiles[i+1])
						}
						if height > tileHeight && b.y+b.h > height {
							t.Fatalf("%d agents in %dx%d: %+v is cut", n, width, height, b)
						}
					}
					if !seen {
						t.Fatalf("%d agents in %dx%d: agent %d is out of sight", n, width, height, selected)
					}
				}
			}
		}
	}
}

func TestTheBoardGivesRoomToThoseWhoWork(t *testing.T) {
	tiles, _, _ := boardLayout([]bool{true, true, false}, 0, 120, 31)
	if tiles[0].h != 22 || tiles[2].h != tileIdle || tiles[2].w != 120 {
		t.Errorf("%+v", tiles)
	}
	if tiles, _, _ = boardLayout([]bool{false, false, false}, 0, 120, 31); tiles[0].h != 15 || tiles[2].h != 15 {
		t.Errorf("nobody works: %+v", tiles)
	}
	if tiles, _, _ = boardLayout([]bool{true, true, true, true}, 0, 160, 31); tiles[1].y != 0 || tiles[2].y == 0 {
		t.Errorf("four agents are no square: %+v", tiles)
	}
}

func TestArrowsMoveBetweenPanes(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	crowd(s, 5) // two, two and one
	for _, step := range []struct {
		key  string
		want int
	}{{"right", 1}, {"down", 3}, {"left", 2}, {"down", 4}, {"down", 4}, {"up", 2}, {"up", 0}, {"up", 0}, {"left", 0}, {"l", 1}, {"j", 3}} {
		if loopType(s, step.key); s.agent != step.want {
			t.Fatalf("%s went to agent %d, want %d", step.key, s.agent, step.want)
		}
	}
}

func TestTheMouseWorksOnTheBoard(t *testing.T) {
	fakeLoops(t, nil)
	s := fixtureLoopScreen(t, wideWidth)
	// find is where a text stands on the screen, the header included.
	find := func(text string) (x, y int) {
		t.Helper()
		for y, line := range strings.Split(ansi.Strip(s.View(frameOf(wideWidth))), "\n") {
			if i := strings.Index(line, text); i >= 0 {
				return ansi.StringWidth(line[:i]), y + headerHeight
			}
		}
		t.Fatalf("no %q on screen", text)
		return 0, 0
	}
	click := func(text string) tea.Cmd {
		x, y := find(text)
		_, cmd := s.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		return cmd
	}
	if click("Two cases overlap"); s.agent != 1 || s.inRounds {
		t.Fatalf("agent %d", s.agent)
	}
	if click("session at 96%"); s.agent != 2 {
		t.Fatalf("agent %d", s.agent)
	}
	click("claude@work ")
	if click("claude@work "); s.agent != 0 || !s.inRounds {
		t.Fatalf("a second click: agent %d, rounds %v", s.agent, s.inRounds)
	}
	v, _ := s.selected()
	if click("API Error"); s.round != 11 {
		t.Fatalf("round %d", s.round)
	}
	s.Update(tea.MouseMsg{X: 1, Y: 8, Button: tea.MouseButtonWheelDown})
	if rounds := s.agentRounds(v); rounds[s.roundIndex(rounds)].N != 10 {
		t.Errorf("the wheel went to round %d", s.round)
	}
	loopType(s, "esc")
	loopSettle(s, click("read-the-docs"))
	if v, _ = s.selected(); v.ID != "read-the-docs" {
		t.Errorf("%s is selected", v.ID)
	}
}

func TestAPaneNeverStartsInTheMiddleOfAText(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	lines := []loop.Line{{Text: "one\n\ntwo\n\nthree\n\nfour"}, {Text: "last"}}
	for most, want := range map[int]string{1: "last", 2: "last", 3: "last", 4: "… three four last", 5: "one two three four last"} {
		if got := ansi.Strip(strings.Join(s.liveTail(lines, "", 40, most), " ")); got != want {
			t.Errorf("in %d lines: %q, want %q", most, got, want)
		}
	}
}

func TestTheStripKeepsTheSelectedLoopInSight(t *testing.T) {
	s := fixtureLoopScreen(t, narrowWidth)
	v := s.loops[2]
	s.loops = nil
	for _, name := range []string{"one", "two", "three", "four", "five", "six"} {
		v.ID = name + "-" + strings.Repeat("x", 20)
		s.loops = append(s.loops, v)
	}
	for i := range s.loops {
		s.cursor = i
		line, spans := s.strip(narrowWidth)
		if w := ansi.StringWidth(line); w != narrowWidth {
			t.Errorf("loop %d: %d cells", i, w)
		}
		seen := false
		for _, sp := range spans {
			name := ansi.Cut(ansi.Strip(line), sp.from+2, sp.to)
			if name != s.loops[sp.loop].ID {
				t.Errorf("loop %d: %q stands where %q should", i, name, s.loops[sp.loop].ID)
			}
			seen = seen || sp.loop == i
		}
		if !seen {
			t.Errorf("loop %d is out of sight: %q", i, ansi.Strip(line))
		}
	}
}

func TestALongAnswerScrolls(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	s.rounds[3].Answer = strings.Repeat("a line\n\n", 60) + "THE-END"
	loopType(s, "enter", "down")
	see := func() string { return ansi.Strip(s.View(frameOf(wideWidth))) }
	if view := see(); strings.Contains(view, "THE-END") || !strings.Contains(view, "more · shift+↑/↓") {
		t.Fatalf("a long answer:\n%s", view)
	}
	for range 60 {
		loopType(s, "shift+down")
	}
	if view := see(); !strings.Contains(view, "THE-END") {
		t.Errorf("its end cannot be reached:\n%s", view)
	}
	if loopType(s, "down", "up"); strings.Contains(see(), "THE-END") {
		t.Error("another round opens scrolled")
	}
}

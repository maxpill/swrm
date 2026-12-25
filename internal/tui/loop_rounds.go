// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/loop"
)

const (
	// roundsHeadRows are the agent, its facts and a blank above the list.
	roundsHeadRows = 3
	// answerHeadRows are the round and a blank above its answer.
	answerHeadRows = 2
)

var scrollAnswer = key.NewBinding(key.WithKeys("shift+up", "shift+down"), key.WithHelp("shift+↑/↓", "scroll the answer"))

// roundsOf are the finished rounds of an agent, the newest first.
func (s *loopScreen) roundsOf(v loop.View, agent string) []loop.Round {
	if s.of != v.ID {
		return nil
	}
	var out []loop.Round
	for i := len(s.rounds) - 1; i >= 0; i-- {
		if s.rounds[i].Agent == agent {
			out = append(out, s.rounds[i])
		}
	}
	return out
}

// agentRounds are the rounds of the selected agent, the newest first. The one
// that runs is among them, with no time taken.
func (s *loopScreen) agentRounds(v loop.View) []loop.Round {
	out := s.roundsOf(v, s.selectedAgent(v).Name)
	if st, ok := s.agentStatus(v); ok && v.Running && st.State == loop.Working {
		out = append([]loop.Round{{Agent: s.selectedAgent(v).Name, N: st.Round + 1, Profile: st.Profile, Session: st.Session, Started: st.Since}}, out...)
	}
	return out
}

func roundRuns(r loop.Round) bool { return r.Took == 0 && r.Error == "" && r.Answer == "" }

// roundIndex is where the selected round is. It keeps its number when it ends
// and when newer ones come.
func (s *loopScreen) roundIndex(rounds []loop.Round) int {
	for i, r := range rounds {
		if r.N == s.round {
			return i
		}
	}
	return 0
}

func (s *loopScreen) pickRound(rounds []loop.Round, i int) {
	if len(rounds) > 0 {
		s.round, s.answer = rounds[clampIndex(i, len(rounds))].N, scroller{}
	}
}

func (s *loopScreen) roundsHead(v loop.View, width int) []string {
	if s.agent >= agents(v) {
		return []string{"", "", ""}
	}
	a, st := v.Agents[s.agent], v.Status.Agents[s.agent]
	facts := s.agentTally(a, st) + s.t.Faint.Render(" · ") + s.t.Dim.Render(v.ID+" · "+tildePath(onOneLine(a.Dir), s.home))
	return []string{s.agentLine(v, s.agent, false, width), "    " + clip(facts, width-4), ""}
}

func (s *loopScreen) roundsBody(v loop.View, width, height int) []string {
	rounds := s.agentRounds(v)
	if len(rounds) == 0 {
		return []string{"    " + s.t.Faint.Render("no rounds yet")}
	}
	at := s.roundIndex(rounds)
	pane := width
	if width >= minSplit {
		pane = listPane(width)
	}
	answer := strings.Join(s.answerPane(v, rounds[at], width-listPane(width)-3, height), "\n")
	return strings.Split(twoPane(s.t, width, height, strings.Join(s.roundList(v, rounds, at, pane, height), "\n"), answer), "\n")
}

func (s *loopScreen) roundList(v loop.View, rounds []loop.Round, at, width, height int) []string {
	now := s.now()
	clocks, took := 0, 0
	for _, r := range rounds {
		clocks, took = max(clocks, len(clockOf(r.Started, now))), max(took, len(loop.Span(r.Took)))
	}
	took = max(took, len(loop.Span(now.Sub(rounds[0].Started))))
	number := len(strconv.Itoa(rounds[0].N))
	first, last := listWindow(at, len(rounds), height)
	out := make([]string, 0, last-first)
	for i := first; i < last; i++ {
		r, ink := rounds[i], s.t.Ink(i == at)
		mark, span, says := ink.Dim().Render("✓"), loop.Span(r.Took), ink.Text().Render(firstSentence(roundAnswer(r)))
		switch {
		case roundRuns(r):
			mark, span, says = ink.Good().Render("●"), loop.Span(now.Sub(r.Started)), ink.Dim().Render("running")
			if live := s.lastLine(v); live != "" {
				says = ink.Dim().Render(live)
			}
		case r.Error == loop.StoppedRound:
			mark, says = ink.Dim().Render("○"), ink.Dim().Render("stopped before it was done")
		case r.Error != "":
			mark, says = ink.Err().Render("✗"), ink.Err().Render(firstSentence(adapter.StripControls(r.Error)))
		}
		lead := mark + " " + ink.Dim().Render(fmt.Sprintf("%*d  %-*s  %*s", number, r.N, clocks, clockOf(r.Started, now), took, span)) + "  "
		out = append(out, row(s.t, i == at, width, clip(lead+says, width-2)))
	}
	return out
}

// lastLine is the newest thing the selected agent said or did.
func (s *loopScreen) lastLine(v loop.View) string {
	if s.agent >= len(s.live) || s.of != v.ID || len(s.live[s.agent]) == 0 {
		return ""
	}
	lines := s.live[s.agent]
	return strings.Join(strings.Fields(ansi.Strip(strings.Join(s.liveLine(lines[len(lines)-1], v.Agents[s.agent].Dir, 200), " "))), " ")
}

// firstSentence is the first line of a text that says something, without the
// marks of its markdown.
func firstSentence(text string) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>*-` ")); line != "" {
			return onOneLine(strings.NewReplacer("**", "", "`", "").Replace(line))
		}
	}
	return ""
}

// answerPane is the selected round whole: what the agent says and does while it
// runs, and its answer afterwards.
func (s *loopScreen) answerPane(v loop.View, r loop.Round, width, height int) []string {
	t, now := s.t, s.now()
	a := v.Agents[s.agent]
	facts := []string{fmt.Sprintf("round %d", r.N), "since " + clockOf(r.Started, now)}
	if !roundRuns(r) {
		facts[1] = clockOf(r.Started, now) + " to " + clockOf(r.Started.Add(r.Took), now)
	}
	if r.Profile != "" && r.Profile != a.Profile {
		facts = append(facts, "on "+a.CLI+"@"+r.Profile)
	}
	out := []string{t.Dim.Render(fitFacts(facts, width)), ""}
	room := max(1, height-answerHeadRows)
	if !roundRuns(r) {
		sc := s.answer
		sc.hint = "shift+↑/↓"
		return append(out, strings.Split(sc.window(t, strings.Join(s.roundSays(r, width), "\n"), room), "\n")...)
	}
	if s.agent < len(s.live) {
		out = append(out, s.liveTail(s.live[s.agent], a.Dir, width, room)...)
	}
	return out
}

// scrollAnswerBy scrolls the answer beside the list.
func (s *loopScreen) scrollAnswerBy(v loop.View, step int) {
	rounds := s.agentRounds(v)
	if len(rounds) == 0 {
		return
	}
	lines := s.roundSays(rounds[s.roundIndex(rounds)], s.width-listPane(s.width)-3)
	s.answer.by(step, len(lines), s.roundsHeight()-answerHeadRows)
}

func (s *loopScreen) roundsHeight() int {
	return max(1, s.height-chromeHeight-len(s.foot(s.width))-roundsHeadRows)
}

// moveInRounds steps through the rounds or scrolls the answer, and reports
// whether msg was either.
func (s *loopScreen) moveInRounds(msg tea.KeyMsg) bool {
	v, _ := s.selected()
	rounds := s.agentRounds(v)
	switch {
	case key.Matches(msg, s.keys.Up):
		s.pickRound(rounds, s.roundIndex(rounds)-1)
	case key.Matches(msg, s.keys.Down):
		s.pickRound(rounds, s.roundIndex(rounds)+1)
	case key.Matches(msg, peekUp):
		s.scrollAnswerBy(v, -3)
	case key.Matches(msg, peekDown):
		s.scrollAnswerBy(v, 3)
	case key.Matches(msg, scrollPgUp):
		s.scrollAnswerBy(v, -s.roundsHeight())
	case key.Matches(msg, scrollPgDown):
		s.scrollAnswerBy(v, s.roundsHeight())
	default:
		return false
	}
	return true
}

func (s *loopScreen) wheelRounds(v loop.View, x, step int) {
	if s.width >= minSplit && x >= listPane(s.width) {
		s.scrollAnswerBy(v, step)
		return
	}
	rounds := s.agentRounds(v)
	s.pickRound(rounds, s.roundIndex(rounds)+step/3)
}

// clickRound selects the round at row y of the list, and opens the conversation
// of one that is, or of the answer.
func (s *loopScreen) clickRound(v loop.View, x, y int) tea.Cmd {
	rounds := s.agentRounds(v)
	at := s.roundIndex(rounds)
	if s.width >= minSplit && x >= listPane(s.width) {
		return s.openChat(v)
	}
	first, last := listWindow(at, len(rounds), s.roundsHeight())
	if y < 0 || first+y >= last {
		return nil
	}
	if first+y == at {
		return s.openChat(v)
	}
	s.pickRound(rounds, first+y)
	return nil
}

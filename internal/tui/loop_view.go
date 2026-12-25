// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/loop"
)

const (
	// loopRoundsShown bounds the rounds in the details, the newest first.
	loopRoundsShown = 30
	// loopPromptLines and loopAnswerLines cut long texts beside the list; the
	// details show the prompt whole and more of an answer.
	loopPromptLines  = 3
	loopAnswerLines  = 2
	loopAnswerOpened = 12
)

func (s *loopScreen) bodyHeight() int { return max(1, s.height-chromeHeight) }

func (s *loopScreen) View(f Frame) string {
	if s.form != nil {
		return s.form.fit(f.Width, f.Height)
	}
	var foot []string
	switch {
	case s.ask != nil:
		foot = append([]string{""}, s.ask.view(s.t, f.Width)...)
	case s.err != "":
		foot = append([]string{""}, strings.Split(wrapped(s.t.Err, "  ", s.err, f.Width), "\n")...)
	}
	height := max(1, f.Height-len(foot))
	body := s.body(f.Width, height)
	if n := lineCount(body); len(foot) > 0 && n < height && s.ask == nil {
		height = n
	}
	lines := strings.Split(body, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(append(lines, foot...), "\n")
}

func (s *loopScreen) body(width, height int) string {
	t := s.t
	switch {
	case len(s.loops) == 0 && !s.read:
		return ""
	case len(s.loops) == 0:
		return strings.Join([]string{
			"  " + t.Dim.Render("no loops yet"), "",
			wrapped(t.Faint, "  ", "n starts one: the same prompt again and again, in as many agents as you like, everything approved, until the time you set or until you stop it", width),
		}, "\n")
	case s.open:
		return s.scroll.window(t, s.opened(), height)
	}
	pane := width
	if width >= minSplit {
		pane = listPane(width)
	}
	return twoPane(t, width, height, s.list(pane, height), s.detail(width-listPane(width)-3, height))
}

func (s *loopScreen) list(width, height int) string {
	start, end := listWindowOffset(s.cursor, len(s.loops), height, 0)
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		ink := s.t.Ink(i == s.cursor)
		v := s.loops[i]
		tally := loop.Tally(v)
		if v.Interrupted() || v.Status.Finishing && v.Running {
			tally = loop.Says(v) + " · " + tally
		}
		tally += "  " + pad(strings.TrimSpace(relTimeFrom(v.Started, s.now())), 3)
		name := max(8, width-6-ansi.StringWidth(tally))
		lines = append(lines, row(s.t, i == s.cursor, width,
			loopMark(ink, v)+" "+ink.Text().Render(pad(clip(v.ID, name), name))+"  "+ink.Dim().Render(tally)))
	}
	return strings.Join(lines, "\n")
}

func loopMark(ink rowInk, v loop.View) string {
	switch {
	case v.Running:
		return ink.Good().Render("●")
	case v.Interrupted():
		return ink.Warn().Render("!")
	}
	return ink.Dim().Render("○")
}

func agentMark(t *Theme, v loop.View, s loop.AgentStatus) string {
	switch {
	case v.Interrupted():
		return t.Warn.Render("!")
	case s.State == loop.Working:
		return t.Good.Render("●")
	case s.State == loop.Waiting:
		return t.Warn.Render("◌")
	}
	return t.Dim.Render("○")
}

// detail is the selected loop: what it is, what its agents do and what the
// rounds answered. height cuts the texts to fit beside the list; 0 is all.
func (s *loopScreen) detail(width, height int) string {
	v, ok := s.selected()
	if !ok {
		return ""
	}
	t, now := s.t, s.now()
	promptLines, answerLines, rounds := loopPromptLines, loopAnswerLines, height
	if height == 0 {
		promptLines, answerLines, rounds = 0, loopAnswerOpened, loopRoundsShown
	}
	out := []string{
		t.Title.Render(clip(v.ID, width)),
		wrapped(t.Dim, "", strings.Join(loopFacts(v, now), " · "), width),
		t.Dim.Render(clip(loopPlace(v, s.home), width)), "",
		firstLines(t.Text.Render, adapter.StripControls(v.Prompt), width, promptLines), "",
	}
	if v.Status.Problem != "" {
		out = append(out, wrapped(t.Warn, "", onOneLine(v.Status.Problem), width), "")
	}
	names := 0
	for _, a := range v.Agents {
		names = max(names, ansi.StringWidth(a.Name))
	}
	for i, a := range v.Agents {
		if i >= len(v.Status.Agents) {
			break
		}
		st := v.Status.Agents[i]
		tally := fmt.Sprintf("%d ok", st.OK)
		if st.Failed > 0 {
			tally += fmt.Sprintf(", %d failed", st.Failed)
		}
		lead := agentMark(t, v, st) + " " + t.CLI(a.CLI).Render(pad(a.Name, names)) + "  " + t.Dim.Render(tally)
		out = append(out, clip(lead, width))
		if says := onOneLine(loop.Doing(v, st, now)); says != "" {
			out = append(out, wrapped(t.Dim, "    ", says, width))
		}
	}
	if s.of != v.ID {
		return strings.Join(out, "\n")
	}
	for i := len(s.rounds) - 1; i >= max(0, len(s.rounds)-rounds); i-- {
		r := s.rounds[i]
		says, ink := adapter.StripControls(r.Answer), t.Text
		if r.Error != "" {
			says, ink = adapter.StripControls(r.Error), t.Err
		}
		if r.Error == loop.StoppedRound {
			ink = t.Dim
		}
		head := fmt.Sprintf("%s · round %d · %s", clockOf(r.Started.Add(r.Took), now), r.N, r.Took.Round(time.Second))
		out = append(out, "", clip(t.CLI(cliOfAgent(v, r.Agent)).Render(r.Agent)+"  "+t.Faint.Render(head), width))
		if says != "" {
			out = append(out, lastTextLines(ink.Render, says, width, answerLines))
		}
	}
	return strings.Join(out, "\n")
}

// opened is the detail on a screen of its own.
func (s *loopScreen) opened() string {
	return "  " + strings.ReplaceAll(s.detail(s.width-4, 0), "\n", "\n  ")
}

func cliOfAgent(v loop.View, name string) string {
	for _, a := range v.Agents {
		if a.Name == name {
			return a.CLI
		}
	}
	return ""
}

// loopFacts is the state, the start and what ends the loop.
func loopFacts(v loop.View, now time.Time) []string {
	facts := []string{loop.Says(v) + ", started " + clockOf(v.Started, now)}
	if !v.Until.IsZero() {
		facts = append(facts, "until "+clockOf(v.Until, now))
	}
	if v.Rounds > 0 {
		facts = append(facts, plural(v.Rounds, "round")+" each")
	}
	if v.UntilDone {
		facts = append(facts, "ends when done")
	}
	if v.SameChat {
		facts = append(facts, "one conversation")
	}
	if v.Running && v.Awake && v.Status.Problem == "" {
		facts = append(facts, "keeps the Mac awake")
	}
	return facts
}

func loopPlace(v loop.View, home string) string {
	dir := tildePath(onOneLine(v.Dir), home)
	if v.Race != "" {
		return dir + " · a worktree each: swrm race show " + v.Race
	}
	return dir
}

// clockOf names the day only when it is another one.
func clockOf(at, now time.Time) string {
	at = at.In(now.Location())
	if at.YearDay() == now.YearDay() && at.Year() == now.Year() {
		return at.Format("15:04")
	}
	return at.Format("Mon 15:04")
}

// firstLines wraps text and keeps its first most lines, 0 for all.
func firstLines(ink func(...string) string, text string, width, most int) string {
	lines := strings.Split(flow(strings.TrimSpace(text), width), "\n")
	if most > 0 && len(lines) > most {
		lines = lines[:most:most]
		for strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if last := &lines[len(lines)-1]; ansi.StringWidth(*last)+2 <= width {
			*last += " …"
		} else {
			*last = ansi.Truncate(*last, width-1, "") + "…"
		}
	}
	return inkLines(ink, lines)
}

// lastTextLines wraps text and keeps its last most lines: an answer ends with
// what matters.
func lastTextLines(ink func(...string) string, text string, width, most int) string {
	var lines []string
	for _, l := range strings.Split(flow(strings.TrimSpace(text), width), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > most {
		lines = lines[len(lines)-most:]
		lines[0] = clip("… "+lines[0], width)
	}
	return inkLines(ink, lines)
}

func inkLines(ink func(...string) string, lines []string) string {
	for i, l := range lines {
		lines[i] = ink(l)
	}
	return strings.Join(lines, "\n")
}

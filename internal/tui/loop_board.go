// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/loop"
)

const (
	// tileWidth and tileHeight are the least a pane can say something in, and
	// tileIdle is the height of one that only says why nothing happens.
	tileWidth  = 50
	tileHeight = 6
	tileIdle   = 8
	// tileSep is the rule between two panes with a blank on each side.
	tileSep = 3
	// tileIndent puts what a pane says under the name of its agent.
	tileIndent = 4
)

// tile is where the pane of an agent stands on the board, in cells.
type tile struct{ agent, x, y, w, h int }

// boardLayout places one pane per agent, busy telling which of them work. The
// last row fills the whole width, and rows that do not fit are counted in above
// and below: the row of the selected agent always shows.
func boardLayout(busy []bool, selected, width, height int) (tiles []tile, above, below int) {
	n := len(busy)
	if n == 0 {
		return nil, 0, 0
	}
	cols := 1
	if width >= minSplit {
		cols = min(n, width/tileWidth)
	}
	for cols > 2 && n%cols != 0 && n%(cols-1) == 0 {
		cols--
	}
	rows := (n + cols - 1) / cols
	fits := max(1, (height+1)/(tileHeight+1))
	if rows > fits {
		height = max(1, height-1) // the line that counts the others
		fits = max(1, (height+1)/(tileHeight+1))
	}
	first, end := listWindow(selected/cols, rows, fits)
	above, below = first*cols, n-min(n, end*cols)
	heights := rowHeights(busy, cols, first, end, height-(end-first-1))
	y := 0
	for r := first; r < end; r++ {
		in := min(cols, n-r*cols)
		room, x := width-tileSep*(in-1), 0
		for c := range in {
			w := room / in
			if c < room%in {
				w++
			}
			tiles = append(tiles, tile{agent: r*cols + c, x: x, y: y, w: w, h: heights[r-first]})
			x += w + tileSep
		}
		y += heights[r-first] + 1
	}
	return tiles, above, below
}

// rowHeights shares room between the rows on show: one where nobody works gets
// little, so the others get more.
func rowHeights(busy []bool, cols, first, end, room int) []int {
	out := make([]int, end-first)
	left := len(out)
	idle := min(tileIdle, room/len(out))
	for i := range out {
		if row := busy[(first+i)*cols : min(len(busy), (first+i+1)*cols)]; !slices.Contains(row, true) {
			out[i] = idle
			room, left = room-idle, left-1
		}
	}
	if left == 0 { // nobody works anywhere
		clear(out)
		room, left = room+idle*len(out), len(out)
	}
	for i := range out {
		if out[i] == 0 {
			out[i] = (room + left - 1) / left
			room, left = room-out[i], left-1
		}
	}
	return out
}

func (s *loopScreen) View(f Frame) string {
	if s.form != nil {
		return s.form.fit(f.Width, f.Height)
	}
	foot := s.foot(f.Width)
	body := s.body(f.Width, max(1, f.Height-len(foot)))
	return strings.Join(append(body, foot...), "\n")
}

// foot is the question or the error under the body.
func (s *loopScreen) foot(width int) []string {
	switch {
	case s.ask != nil:
		return append([]string{""}, s.ask.view(s.t, width)...)
	case s.err != "":
		return append([]string{""}, strings.Split(wrapped(s.t.Err, "  ", s.err, width), "\n")...)
	}
	return nil
}

// body is at most height lines.
func (s *loopScreen) body(width, height int) []string {
	t := s.t
	v, ok := s.selected()
	switch {
	case !ok && !s.read:
		return nil
	case !ok:
		return append([]string{"  " + t.Dim.Render("no loops yet"), ""},
			strings.Split(wrapped(t.Faint, "  ", "n starts one: the same prompt again and again, in as many agents as you like, everything approved, until the time you set or until you stop it", width), "\n")...)
	}
	var out []string
	if s.inRounds {
		out = append(s.roundsHead(v, width), s.roundsBody(v, width, max(1, height-roundsHeadRows))...)
	} else {
		out = s.boardHead(v, width)
		out = append(out, s.board(v, width, max(1, height-len(out)))...)
	}
	return out[:min(len(out), height)]
}

// boardHead is the loops, the facts of the selected one and its prompt.
func (s *loopScreen) boardHead(v loop.View, width int) []string {
	t := s.t
	line, _ := s.strip(width)
	out := []string{line}
	ink := t.Dim
	if v.Interrupted() {
		ink = t.Warn
	}
	out = append(out, ink.Render(fitFacts(loopFacts(v, s.now(), s.home), width)), t.Text.Render(clip(onOneLine(v.Prompt), width)))
	if v.Status.Problem != "" {
		out = append(out, strings.Split(wrapped(t.Warn, "", onOneLine(v.Status.Problem), width), "\n")...)
	}
	return append(out, "")
}

// stripLabel is the most cells the name of a loop takes in the strip.
const stripLabel = 32

// span is a loop's place in the strip.
type span struct{ loop, from, to int }

// strip is every loop on one line, as many as fit around the selected one.
func (s *loopScreen) strip(width int) (string, []span) {
	const gap = 3
	t := s.t
	hint := ""
	if len(s.loops) > 1 {
		hint = "[ ] loop"
	}
	room := width - ansi.StringWidth(hint) - gap
	label := func(i int) string { return clip(s.loops[i].ID, max(8, min(stripLabel, room-2))) }
	size := func(i int) int { return 2 + ansi.StringWidth(label(i)) }
	first, last := s.cursor, s.cursor
	used := size(s.cursor)
	for grown := true; grown; {
		grown = false
		if last+1 < len(s.loops) && used+gap+size(last+1)+2*gap <= room {
			last++
			used += gap + size(last)
			grown = true
		}
		if first > 0 && used+gap+size(first-1)+2*gap <= room {
			first--
			used += gap + size(first)
			grown = true
		}
	}
	var b strings.Builder
	x := 0
	if first > 0 {
		b.WriteString(t.Faint.Render("…") + "  ")
		x = gap
	}
	spans := make([]span, 0, last-first+1)
	for i := first; i <= last; i++ {
		if i > first {
			b.WriteString(strings.Repeat(" ", gap))
			x += gap
		}
		ink := t.Dim
		if i == s.cursor {
			ink = t.TabActive
		}
		b.WriteString(loopMark(t.Ink(false), s.loops[i]) + " " + ink.Render(label(i)))
		spans = append(spans, span{i, x, x + size(i)})
		x += size(i)
	}
	if last < len(s.loops)-1 {
		b.WriteString("  " + t.Faint.Render("…"))
	}
	return pad(b.String(), width-ansi.StringWidth(hint)) + t.Faint.Render(hint), spans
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

func agentMark(ink rowInk, v loop.View, st loop.AgentStatus) string {
	switch {
	case v.Interrupted():
		return ink.Warn().Render("!")
	case st.State == loop.Working:
		return ink.Good().Render("●")
	case st.State == loop.Waiting:
		return ink.Warn().Render("◌")
	}
	return ink.Dim().Render("○")
}

// loopFacts is when the loop ends, what it did, where it works and how, the
// facts that matter most first.
func loopFacts(v loop.View, now time.Time, home string) []string {
	var facts []string
	switch {
	case v.Interrupted():
		facts = append(facts, "cut off, r goes on")
	case !v.Running:
		facts = append(facts, "ended "+clockOf(v.Status.Ended, now))
	case v.Status.Finishing:
		facts = append(facts, "ends after the running rounds")
	case !v.Until.IsZero():
		facts = append(facts, "until "+clockOf(v.Until, now)+", "+minutes(v.Until.Sub(now))+" left")
	case v.Rounds > 0:
		facts = append(facts, plural(v.Rounds, "round")+" each")
	default:
		facts = append(facts, "until you stop it")
	}
	place := tildePath(onOneLine(v.Dir), home)
	if v.Race != "" {
		place += ", a worktree each"
	}
	facts = append(facts, loop.Tally(v), place, "since "+clockOf(v.Started, now))
	if v.Rounds > 0 && !v.Until.IsZero() {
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

// fitFacts joins the facts that fit, the first one always.
func fitFacts(facts []string, width int) string {
	const sep = " · "
	out := facts[0]
	for _, f := range facts[1:] {
		if ansi.StringWidth(out+sep+f) > width {
			break
		}
		out += sep + f
	}
	return clip(out, width)
}

// clockOf names the day only when it is another one.
func clockOf(at, now time.Time) string {
	at = at.In(now.Location())
	if at.YearDay() == now.YearDay() && at.Year() == now.Year() {
		return at.Format("15:04")
	}
	return at.Format("Mon 15:04")
}

// minutes is a time to go, which need not count the seconds.
func minutes(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	return strings.TrimSuffix(loop.Span(d.Round(time.Minute)), " 0s")
}

func (s *loopScreen) layout(v loop.View, width, height int) (tiles []tile, above, below int) {
	busy := make([]bool, agents(v))
	for i := range busy {
		busy[i] = v.Running && v.Status.Agents[i].State == loop.Working
	}
	return boardLayout(busy, s.agent, width, height)
}

// board draws the panes, thin rules between them.
func (s *loopScreen) board(v loop.View, width, height int) []string {
	t := s.t
	tiles, above, below := s.layout(v, width, height)
	if len(tiles) == 0 {
		return []string{t.Dim.Render("starting…")}
	}
	var out []string
	var upper []tile
	for len(tiles) > 0 {
		n := 1
		for n < len(tiles) && tiles[n].y == tiles[0].y {
			n++
		}
		row := tiles[:n]
		tiles = tiles[n:]
		if upper != nil {
			out = append(out, boardRule(t, upper, row, width))
		}
		panes := make([][]string, n)
		for i, b := range row {
			panes[i] = s.pane(v, b)
		}
		for l := range row[0].h {
			var line strings.Builder
			for i, b := range row {
				if i > 0 {
					line.WriteString(t.Rule.Render(" │ "))
				}
				if i == n-1 {
					line.WriteString(panes[i][l])
				} else {
					line.WriteString(pad(panes[i][l], b.w))
				}
			}
			out = append(out, line.String())
		}
		upper = row
	}
	if above+below > 0 {
		var hidden []string
		if above > 0 {
			hidden = append(hidden, "↑ "+plural(above, "more agent"))
		}
		if below > 0 {
			hidden = append(hidden, "↓ "+plural(below, "more agent"))
		}
		out = append(out, "  "+t.Faint.Render(strings.Join(hidden, " · ")))
	}
	return out
}

// boardRule is the line between two rows, joined to the rules in them.
func boardRule(t *Theme, upper, lower []tile, width int) string {
	line := []rune(strings.Repeat("─", width))
	for _, b := range upper[1:] {
		line[b.x-2] = '┴'
	}
	for _, b := range lower[1:] {
		if at := b.x - 2; line[at] == '┴' {
			line[at] = '┼'
		} else {
			line[at] = '┬'
		}
	}
	return t.Rule.Render(string(line))
}

// pane is one agent in h lines of w cells: who and since when, what came of it,
// and under that what it does now or why it does not.
func (s *loopScreen) pane(v loop.View, b tile) []string {
	a, st := v.Agents[b.agent], v.Status.Agents[b.agent]
	width := max(10, b.w-tileIndent)
	out := []string{s.agentLine(v, b.agent, b.agent == s.agent, b.w), clip(s.agentTally(a, st), width)}
	room := b.h - len(out)
	working := v.Running && st.State == loop.Working
	if working && b.agent < len(s.live) && s.of == v.ID {
		out = append(out, s.liveTail(s.live[b.agent], a.Dir, width, room)...)
	}
	if !working {
		out = append(out, s.idle(v, a, st, width, room)...)
	}
	for i := 1; i < len(out); i++ {
		out[i] = strings.Repeat(" ", tileIndent) + out[i]
	}
	if len(out) > b.h {
		out = out[:b.h]
	}
	for len(out) < b.h {
		out = append(out, "")
	}
	return out
}

// agentLine is an agent's name with what it is up to on the right.
func (s *loopScreen) agentLine(v loop.View, i int, selected bool, width int) string {
	ink, a, st := s.t.Ink(selected), v.Agents[i], v.Status.Agents[i]
	now := loop.Now(v, st, s.now())
	name := max(8, width-6-ansi.StringWidth(now))
	return row(s.t, selected, width, agentMark(ink, v, st)+" "+ink.CLI(a.CLI).Render(pad(clip(a.Name, name), name))+"  "+ink.Dim().Render(now))
}

// agentTally is what an agent did so far.
func (s *loopScreen) agentTally(a loop.Agent, st loop.AgentStatus) string {
	t := s.t
	says := fmt.Sprintf("%d ok", st.OK)
	if st.Failed > 0 {
		says += fmt.Sprintf(", %d failed", st.Failed)
	} else if st.OK == 0 {
		says = "no round done yet"
	}
	parts := []string{t.Dim.Render(says)}
	if c := st.Changes; c != nil {
		if size := changeSize(t, c.Added, c.Removed); size != "" {
			parts = append(parts, size)
		} else if c.Files > 0 {
			parts = append(parts, t.Dim.Render(plural(c.Files, "file")))
		}
	}
	if a.Stop == loop.StopAfterRound && st.State == loop.Working {
		parts = append(parts, t.Warn.Render("ends after this round"))
	}
	if st.Profile != "" && st.Profile != a.Profile {
		parts = append(parts, t.Dim.Render("on "+a.CLI+"@"+st.Profile))
	}
	return strings.Join(parts, t.Faint.Render(" · "))
}

// idle says why an agent does nothing and how its last round went.
func (s *loopScreen) idle(v loop.View, a loop.Agent, st loop.AgentStatus, width, room int) []string {
	t := s.t
	var out []string
	if why := onOneLine(st.Note); why != "" && !v.Interrupted() {
		out = strings.Split(wrapped(t.Dim, "", why, width), "\n")
	}
	rounds := s.roundsOf(v, a.Name)
	if len(rounds) == 0 {
		return out
	}
	// One that was stopped says nothing; what came before it does.
	r := rounds[max(0, slices.IndexFunc(rounds, func(r loop.Round) bool { return r.Error != loop.StoppedRound || roundAnswer(r) != "" }))]
	if len(out) > 0 && room > len(out)+2 {
		out = append(out, "")
	}
	head := t.Faint.Render(fmt.Sprintf("round %d, %s", r.N, clockOf(r.Started.Add(r.Took), s.now())))
	return append(append(out, head), tailLines(t, s.roundSays(r, width), width, room-len(out)-1)...)
}

// roundSays is the answer of a round, after what went wrong with it.
func (s *loopScreen) roundSays(r loop.Round, width int) []string {
	t := s.t
	var out []string
	switch {
	case r.Error == loop.StoppedRound:
		out = append(out, t.Dim.Render("stopped before it was done"))
	case r.Error != "":
		out = strings.Split(wrapped(t.Err, "", adapter.StripControls(strings.TrimSpace(r.Error)), width), "\n")
	}
	if a := roundAnswer(r); a != "" {
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, strings.Split(renderReply(t, a, width, false), "\n")...)
	}
	return out
}

// roundAnswer is an answer without the word that ends the loop.
func roundAnswer(r loop.Round) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(adapter.StripControls(r.Answer)), loop.DoneWord))
}

// liveCut is the least room worth the end of a text whose start does not fit.
const liveCut = 3

// liveTail is the end of what an agent says and does, in at most most lines.
func (s *loopScreen) liveTail(lines []loop.Line, dir string, width, most int) []string {
	var out []string
	for i := len(lines) - 1; i >= 0 && len(out) < most; i-- {
		says, room := s.liveLine(lines[i], dir, width), most-len(out)
		if len(says) > room {
			if room >= liveCut {
				out = append(append([]string{s.t.Faint.Render("…")}, says[len(says)-room+1:]...), out...)
			}
			break
		}
		out = append(says, out...)
	}
	return out
}

func (s *loopScreen) liveLine(l loop.Line, dir string, width int) []string {
	t := s.t
	if c := l.Call; c != nil {
		call := adapter.ToolCall{Name: c.Name, Label: c.Label, Summary: c.Summary, Files: c.Files}
		lead := pad(clip(verbOf(call), width/3), verbCol) + "  "
		size := changeSize(t, c.Added, c.Removed)
		room := width - ansi.StringWidth(lead)
		if size != "" {
			room -= ansi.StringWidth(size) + 2
			size = "  " + size
		}
		return []string{t.Faint.Render(lead) + t.Dim.Render(clip(onOneLine(callText(call, dir, s.home)), room)) + size}
	}
	var out []string
	for line := range strings.SplitSeq(renderReply(t, adapter.StripControls(strings.TrimSpace(l.Text)), width, false), "\n") {
		if strings.TrimSpace(ansi.Strip(line)) != "" {
			out = append(out, line)
		}
	}
	return out
}

// tailLines keeps the last most lines, since an answer ends with what matters,
// and says so when that leaves some out.
func tailLines(t *Theme, lines []string, width, most int) []string {
	if len(lines) <= most {
		return lines
	}
	if most <= 0 {
		return nil
	}
	return append([]string{t.Faint.Render(clip(fmt.Sprintf("… %d lines above", len(lines)-most+1), width))}, lines[len(lines)-most+1:]...)
}

// moveOnBoard steps between the panes, and reports whether msg was a step.
func (s *loopScreen) moveOnBoard(msg tea.KeyMsg, v loop.View) bool {
	switch k := s.keys; {
	case key.Matches(msg, k.Left):
		s.stepPane(v, -1, 0)
	case key.Matches(msg, k.Right):
		s.stepPane(v, 1, 0)
	case key.Matches(msg, k.Up):
		s.stepPane(v, 0, -1)
	case key.Matches(msg, k.Down):
		s.stepPane(v, 0, 1)
	default:
		return false
	}
	return true
}

// stepPane selects the pane to the side of the selected one: in reading order
// sideways, and the one above or below its left edge.
func (s *loopScreen) stepPane(v loop.View, dx, dy int) {
	if dx != 0 {
		s.pickAgent(clampIndex(s.agent+dx, agents(v)))
		return
	}
	// Tall enough for every pane, so none is left out.
	n := agents(v)
	if n == 0 {
		return
	}
	tiles, _, _ := s.layout(v, s.width, n*(tileHeight+1))
	at := tiles[s.agent]
	best := -1
	for i, b := range tiles {
		if (b.y-at.y)*dy <= 0 {
			continue
		}
		if best < 0 || abs(b.y-at.y) < abs(tiles[best].y-at.y) || b.y == tiles[best].y && b.x <= at.x+1 {
			best = i
		}
	}
	if best >= 0 {
		s.pickAgent(best)
	}
}

func abs(n int) int { return max(n, -n) }

// mouse selects what is clicked, opens it when it is selected already, and
// scrolls.
func (s *loopScreen) mouse(m tea.MouseEvent) tea.Cmd {
	v, ok := s.selected()
	if !ok || s.Capturing() {
		return nil
	}
	x, y := m.X, m.Y-headerHeight
	if step := wheelStep(tea.MouseMsg(m)); step != 0 {
		switch {
		case s.inRounds:
			s.wheelRounds(v, x, step)
		default:
			s.stepPane(v, 0, cmp.Compare(step, 0))
		}
		return nil
	}
	if m.Button != tea.MouseButtonLeft || m.Action != tea.MouseActionPress {
		return nil
	}
	if s.inRounds {
		return s.clickRound(v, x, y-roundsHeadRows)
	}
	if y == 0 {
		_, spans := s.strip(s.width)
		for _, sp := range spans {
			if x >= sp.from && x < sp.to {
				return s.pickLoop(sp.loop)
			}
		}
		return nil
	}
	head := len(s.boardHead(v, s.width))
	tiles, _, _ := s.layout(v, s.width, max(1, s.height-chromeHeight-len(s.foot(s.width))-head))
	for _, b := range tiles {
		if x < b.x || x >= b.x+b.w || y-head < b.y || y-head >= b.y+b.h {
			continue
		}
		if b.agent == s.agent {
			s.inRounds, s.round, s.answer = true, 0, scroller{}
			return nil
		}
		s.pickAgent(b.agent)
	}
	return nil
}

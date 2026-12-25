// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
)

// readerPrefs are the view choices that outlive one open, so stepping through
// sessions keeps them.
type readerPrefs struct {
	raw    bool // markdown rendering off
	detail detail
	noRail bool // the prompt rail is hidden
}

// reader is the full-transcript overlay pushed from the session list.
//
// It is deliberately not a Screen. A top-level screen renders from its own
// state and takes no argument, but a reader with nothing selected is a dead
// tab; and inside a fifth screen ↑/↓ would mean "scroll a document" while
// meaning "move within a list" on the other four — the divergence AGENTS.md
// records `tab` causing. The precedent is the help overlay, which is also
// full-screen, also owns its keys, and also has no tab slot.
type reader struct {
	*readerPrefs
	t    *Theme
	sess adapter.Session
	home string
	msgs []adapter.Message
	// incoming is a reload not on screen yet: it replaces msgs together with
	// the render made from it, so indices never mix the two.
	incoming []adapter.Message
	prompts  int

	doc         transcript
	renderedFor int  // the width doc was laid out at; 0 = nothing yet
	renderedRaw bool // the raw doc.bodies were wrapped with
	// open is how far space opened each message, openCalls the calls a click
	// opened: see transcriptOpts.
	open      map[int]int
	openCalls map[callRef]bool

	// vp holds doc.lines as the scroll state; window draws what it shows.
	vp            viewport.Model
	width, height int
	cursorMsg     int

	search textinput.Model
	// found marks a find typed here: esc clears it before it closes the reader,
	// while the words a search hit opened on go with the reader.
	found     bool
	searching bool
	query     string
	matches   []int // doc line numbers, ascending
	matchAt   int
	before    findOrigin
	// seek shows a match once the render that opens hidden ones lands.
	seek bool

	// gen tells this open apart from an earlier one of the same session, whose
	// load or render may still land; renderSeq does the same for renders.
	gen       int
	renderSeq int
	// print is the transcript file as it was read; behind means it has moved on
	// since and the user is reading further up.
	print       string
	behind      bool
	following   bool
	loading     bool
	confirmFork bool
	forkAnchor  string // the message the fork question is about
	note        string
	err         error
}

// reloading is the note of a reload the user asked for.
const reloading = "reloading…"

func newReader(t *Theme, sess adapter.Session, home string, prefs *readerPrefs, width, height int) *reader {
	vp := viewport.New(0, 0)
	vp.KeyMap = readerViewportKeys()
	r := &reader{
		readerPrefs: prefs, t: t, sess: sess, home: home, vp: vp,
		search: newTextInput(t, "find in transcript"), loading: true, open: map[int]int{}, openCalls: map[callRef]bool{},
	}
	r.setSize(width, height)
	return r
}

type readerLoadedMsg struct {
	key   string
	gen   int
	msgs  []adapter.Message
	print string
	err   error
}

// resizeTickMsg fires resizeDebounce after a resize; seq says which.
type resizeTickMsg struct{ seq int }

const resizeDebounce = 120 * time.Millisecond

type readerRenderedMsg struct {
	key   string
	gen   int
	seq   int
	width int
	raw   bool
	msgs  []adapter.Message // what doc was laid out from
	doc   transcript
}

// readerLoadCmd reads the conversation. Messages walks the whole transcript
// and can return tens of megabytes, so it never runs in Update.
func readerLoadCmd(parent context.Context, sess adapter.Session, gen int) tea.Cmd {
	k := session.Key(sess)
	return func() tea.Msg {
		a, ok := adapter.ByID(sess.CLI)
		if !ok {
			return readerLoadedMsg{key: k, gen: gen, err: fmt.Errorf("no adapter for %s", sess.CLI)}
		}
		if !a.Capabilities().StructuredTranscript {
			return readerLoadedMsg{key: k, gen: gen, err: fmt.Errorf("%s has no structured transcript", sess.CLI)}
		}
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		print := sourcePrint(sess.SourcePath) // before the read: a write during it counts as new
		msgs, err := a.Messages(ctx, sess)
		stripMessageControls(msgs)
		return readerLoadedMsg{key: k, gen: gen, msgs: msgs, print: print, err: err}
	}
}

func (s *sessionsScreen) reloadReader() tea.Cmd {
	s.readerGen++
	s.reader.gen, s.reader.loading = s.readerGen, true
	return s.startReaderLoad(s.reader.sess, s.readerGen)
}

// startReaderLoad reads a transcript, stopping the load a step, a reload or a
// close left behind.
func (s *sessionsScreen) startReaderLoad(sess adapter.Session, gen int) tea.Cmd {
	s.cancelReaderLoad()
	ctx, cancel := context.WithCancel(context.Background())
	s.readerCancel = cancel
	return readerLoadCmd(ctx, sess, gen)
}

func (s *sessionsScreen) cancelReaderLoad() {
	if s.readerCancel != nil {
		s.readerCancel()
		s.readerCancel = nil
	}
}

// atEnd reports that the newest turn is what the user is on.
func (r *reader) atEnd() bool {
	return r.vp.AtBottom() && r.cursorMsg >= len(r.msgs)-1
}

// stripMessageControls keeps recorded terminal sequences (an OSC 52 clipboard
// write, a cursor move) from reaching the terminal the transcript is shown on.
func stripMessageControls(msgs []adapter.Message) {
	for i := range msgs {
		msgs[i].Speaker, msgs[i].Text = onOneLine(msgs[i].Speaker), adapter.StripControls(msgs[i].Text)
		for j := range msgs[i].Tools {
			c := &msgs[i].Tools[j]
			c.Name = onOneLine(c.Name)
			for k := range c.Files {
				c.Files[k] = onOneLine(c.Files[k])
			}
			for _, s := range []*string{&c.Summary, &c.Command, &c.Label, &c.Output, &c.Error, &c.Diff, &c.Plan} {
				*s = adapter.StripControls(*s)
			}
			for k := range c.Questions {
				q := &c.Questions[k]
				q.Text, q.Answer = adapter.StripControls(q.Text), adapter.StripControls(q.Answer)
			}
		}
	}
}

// onOneLine makes a recorded name safe to print inside a line.
func onOneLine(s string) string {
	return strings.Join(strings.Fields(adapter.StripControls(s)), " ")
}

// loaded takes a finished read. The first one lands on the newest turn; a
// reload waits for its render.
func (r *reader) loaded(msgs []adapter.Message, err error) tea.Cmd {
	r.loading = false
	if err != nil {
		if r.doc.lines == nil {
			r.err = err
			if r.note == reloading {
				r.note = ""
			}
		} else {
			r.note = "reload failed: " + err.Error()
		}
		return nil
	}
	if r.doc.lines == nil {
		r.msgs = msgs
		r.cursorMsg = max(0, len(msgs)-1)
	} else {
		open, calls := map[int]int{}, map[callRef]bool{}
		for i, level := range r.open {
			open[sameMessage(r.msgs, i, msgs)] = level
		}
		for c := range r.openCalls {
			calls[callRef{sameMessage(r.msgs, c.msg, msgs), c.call}] = true
		}
		r.incoming, r.open, r.openCalls = msgs, open, calls
		if r.note == reloading {
			r.note = "reloaded"
		}
	}
	r.prompts, r.behind = 0, false
	for _, m := range msgs {
		if m.Speaker == "You" {
			r.prompts++
		}
		if !r.sess.LastActiveAt.IsZero() && m.At.After(r.sess.LastActiveAt) {
			r.sess.LastActiveAt = m.At
		}
	}
	r.layout()
	return r.renderCmd()
}

// renderCmd lays the document out off the event loop. Bodies already wrapped
// for this width are passed along, so only their arrangement is redone.
func (r *reader) renderCmd() tea.Cmd {
	r.renderSeq++
	t, old, msgs := r.t, r.msgs, r.msgs
	if r.incoming != nil {
		msgs = r.incoming
	}
	var bodies []string
	if r.renderedFor == r.vp.Width && r.renderedRaw == r.raw {
		bodies = r.doc.bodies
	}
	query := r.query
	if r.searching { // folded text waits for enter
		query = r.before.query
	}
	o := transcriptOpts{
		cli: r.sess.CLI, cwd: r.sess.Cwd, home: r.home, width: r.vp.Width, raw: r.raw,
		detail: r.detail, open: maps.Clone(r.open), openCalls: maps.Clone(r.openCalls), reveal: search.Fold(query),
	}
	out := readerRenderedMsg{
		key: session.Key(r.sess), gen: r.gen, seq: r.renderSeq, width: r.vp.Width, raw: r.raw, msgs: msgs,
	}
	reload := r.incoming != nil
	return func() tea.Msg {
		if reload && bodies != nil {
			bodies = carryBodies(old, bodies, msgs)
		}
		out.doc = renderTranscript(t, msgs, o, bodies)
		return out
	}
}

// accepts reports whether a render result is the one this reader is waiting on.
func (r *reader) accepts(msg readerRenderedMsg) bool {
	return session.Key(r.sess) == msg.key && r.gen == msg.gen && r.renderSeq == msg.seq && msg.width == r.vp.Width
}

// adopt puts a render on screen without moving what the user is looking at.
func (r *reader) adopt(msg readerRenderedMsg) {
	first := len(r.doc.lines) == 0
	reload, atEnd, matched := r.incoming != nil, r.atEnd(), len(r.matches) > 0
	var held, match, origin spot
	var row int
	if !first {
		held, row = r.hold(msg.width != r.renderedFor || msg.raw != r.renderedRaw)
		origin = r.spotAt(r.before.offset)
		if matched {
			match = r.matchSpot()
		}
	}
	if reload {
		for _, i := range []*int{&r.cursorMsg, &r.before.cursor, &held.msg, &match.msg, &origin.msg} {
			*i = sameMessage(r.msgs, *i, msg.msgs)
		}
		r.msgs, r.incoming = msg.msgs, nil
		if r.confirmFork && r.forkAt() < 0 {
			r.confirmFork, r.note = false, "the message to fork at is gone"
		}
	}
	r.doc, r.renderedFor, r.renderedRaw = msg.doc, msg.width, msg.raw
	r.vp.SetContent(strings.Join(r.doc.lines, "\n"))
	r.applyQuery()

	seek := r.seek
	r.seek = false
	switch {
	case len(r.doc.msgLine) == 0:
		return
	case first && len(r.matches) > 0:
		r.jumpToMatch()
		return
	case first:
		r.scrollTo(r.doc.textLine[r.cursorMsg])
		return
	case reload && atEnd:
		r.vp.GotoBottom()
		r.cursorMsg = len(r.msgs) - 1
	default:
		r.vp.SetYOffset(r.doc.lineOf(held) - row)
	}
	r.before.offset = r.doc.lineOf(origin)
	if matched {
		r.matchAt = r.nearestMatch(r.doc.lineOf(match))
	}
	switch {
	case seek && !matched:
		r.findFrom(r.vp.YOffset)
	case seek && !r.matchOnScreen():
		r.jumpToMatch()
	}
}

// hold picks what stays on its screen row through a render: the start of the
// cursor message, or the line at the top once that has scrolled off. enter in
// find, and a layout of other lines (relaid), hold the match on screen instead.
func (r *reader) hold(relaid bool) (held spot, row int) {
	top, line := r.vp.YOffset, r.doc.msgLine[r.cursorMsg]
	switch {
	case (relaid || r.seek) && r.matchOnScreen():
		return r.matchSpot(), r.matches[r.matchAt] - top
	case line < top || r.seek:
		return r.spotAt(top), 0
	}
	return r.doc.spotOf(r.cursorMsg, min(line, len(r.doc.plain)-1)), min(line-top, r.vp.Height-1)
}

func (r *reader) spotAt(line int) spot {
	line = clampIndex(line, len(r.doc.plain))
	return r.doc.spotOf(r.msgAt(line), line)
}

// sameMessage finds message i of old in a fresh read, by anchor: a reload can
// drop a prompt that turned out to be abandoned.
func sameMessage(old []adapter.Message, i int, fresh []adapter.Message) int {
	if i < len(old) {
		if j := slices.IndexFunc(fresh, func(m adapter.Message) bool { return m.Anchor == old[i].Anchor }); j >= 0 {
			return j
		}
	}
	return clampIndex(i, len(fresh))
}

func (r *reader) setSize(width, height int) {
	r.width, r.height = width, max(1, height)
	r.layout()
}

// layout fits the text between the rail and the scrollbar. It runs whenever
// one of them changes, never from view.
func (r *reader) layout() {
	r.vp.Width = max(10, min(readerMeasure, r.width-r.railCols()-barCols))
	r.vp.Height = r.height
	r.vp.SetYOffset(r.vp.YOffset)
}

// needsRender reports that the document has to be rebuilt for the current
// width. Re-rendering on every resize event would lay out the whole
// transcript for a one-column drag.
func (r *reader) needsRender() bool {
	return len(r.msgs) > 0 && r.renderedFor != r.vp.Width
}

// updateReader handles a key while the reader is open. It returns the commands
// the screen should run; closing the reader is done by clearing s.reader.
func (s *sessionsScreen) updateReader(msg tea.KeyMsg) tea.Cmd {
	r := s.reader
	r.note = ""
	if r.confirmFork {
		switch msg.String() {
		case "y", "Y":
			r.confirmFork = false
			r.note = "forking…"
			return s.bg.settled(s.bg.track(forkCmd(r.sess, r.forkAnchor, s.newTab)))
		case "n", "N", "esc":
			r.confirmFork = false
		}
		return nil
	}
	if r.searching {
		return r.updateFind(msg)
	}

	k := readerBindings
	switch {
	case msg.String() == "esc" && r.found && r.query != "":
		r.query, r.found = "", false
		r.search.SetValue("")
		r.applyQuery()
		return r.renderCmd()
	case key.Matches(msg, k.Back):
		s.cancelReaderLoad()
		s.reader = nil
		if tour := s.tour; tour != nil {
			s.tour = nil
			return func() tea.Msg { return gotoScreenMsg{tour.back} }
		}
		return s.previewSelected()
	case key.Matches(msg, k.NextSession):
		return s.stepReader(1)
	case key.Matches(msg, k.PrevSession):
		return s.stepReader(-1)
	case key.Matches(msg, k.Reload):
		if r.loading {
			return nil
		}
		r.err = nil
		r.note = reloading
		return s.reloadReader()
	case key.Matches(msg, k.Help):
		return func() tea.Msg { return readerHelpMsg{} }
	case key.Matches(msg, k.Search):
		r.searching = true
		r.before = findOrigin{query: r.query, offset: r.vp.YOffset, cursor: r.cursorMsg}
		r.search.SetValue("")
		return r.search.Focus()
	case key.Matches(msg, k.NextMatch):
		r.stepMatch(1)
		return nil
	case key.Matches(msg, k.PrevMatch):
		r.stepMatch(-1)
		return nil
	case key.Matches(msg, k.PrevMsg):
		r.moveMsg(-1)
		return nil
	case key.Matches(msg, k.NextMsg):
		r.moveMsg(1)
		return nil
	case key.Matches(msg, k.PrevPrompt):
		r.movePrompt(-1)
		return nil
	case key.Matches(msg, k.NextPrompt):
		r.movePrompt(1)
		return nil
	case key.Matches(msg, k.Copy):
		if r.cursorMsg >= len(r.msgs) {
			return nil
		}
		r.note = "copying…"
		return copyCmd(r.msgs[r.cursorMsg].Text, fmt.Sprintf("message %d", r.cursorMsg+1))
	case key.Matches(msg, k.Raw):
		r.raw = !r.raw
		return r.renderCmd()
	case key.Matches(msg, k.Detail):
		r.detail = r.detail.next()
		clear(r.open)
		clear(r.openCalls)
		return r.renderCmd()
	case key.Matches(msg, k.Expand):
		return r.openMore()
	case key.Matches(msg, k.Rail):
		if !r.railFits() {
			r.note = fmt.Sprintf("the prompt rail needs %d columns and two prompts", railMinWidth)
			return nil
		}
		r.noRail = !r.noRail
		r.layout()
		if !r.needsRender() {
			return nil
		}
		return r.renderCmd()
	case key.Matches(msg, k.Top):
		r.vp.GotoTop()
		r.cursorMsg = 0
		return nil
	case key.Matches(msg, k.Bottom):
		r.vp.GotoBottom()
		r.cursorMsg = max(0, len(r.msgs)-1)
		return nil
	case key.Matches(msg, k.Export):
		s.handoff = nil
		return s.startExportPicker(r.sess, s.costs[session.Key(r.sess)])
	case key.Matches(msg, k.Fork):
		if a, ok := adapter.ByID(r.sess.CLI); !ok || !a.Capabilities().Fork {
			r.note = noForkNote(r.sess.CLI)
		} else if r.canFork() {
			r.confirmFork, r.forkAnchor = true, r.msgs[r.cursorMsg].Anchor
		}
		return nil
	case key.Matches(msg, k.Handoff):
		return s.startHandoff(r.sess)
	case key.Matches(msg, k.Open):
		a, ok := adapter.ByID(r.sess.CLI)
		if !ok || s.resuming {
			return nil
		}
		return s.resumeSession(a, r.sess)
	}

	var cmd tea.Cmd
	r.vp, cmd = r.vp.Update(msg)
	r.syncCursor()
	return cmd
}

// stepReader opens the next or previous session of the list without going back
// to it, or of the tour.
func (s *sessionsScreen) stepReader(dir int) tea.Cmd {
	if tour := s.tour; tour != nil {
		next := *tour
		if next.at += dir; next.at < 0 || next.at >= len(next.keys) {
			s.reader.note = "no more rounds this way"
			return nil
		}
		return findChat(next)
	}
	for i := s.cursor + dir; i >= 0 && i < len(s.rows); i += dir {
		row := s.rows[i]
		if row.isHeader || row.isNewChat {
			continue
		}
		if a, ok := adapter.ByID(row.session.CLI); !ok || !a.Capabilities().StructuredTranscript {
			continue
		}
		s.cursor = i
		return s.openReader(row.session)
	}
	s.reader.note = "no more sessions this way"
	return nil
}

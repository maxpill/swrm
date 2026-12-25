// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/search"
)

// The transcript is drawn in two columns: a mark saying who speaks (❯ you,
// ● the CLI) and the text. Everything lines up on them, raw or rendered, and
// nothing else needs a label.
const (
	// readerGutter holds the cursor mark, left of the two columns.
	readerGutter = "  "
	// markCol is the mark and the space after it.
	markCol = 2
	// textIndent puts a line under the text column.
	textIndent = "  "
)

// markdownBudget is the largest message rendered as markdown. Anything longer
// is a dump, and goes out raw.
const markdownBudget = 64 << 10

// bodiesPerWorker is how many messages earn another render worker.
const bodiesPerWorker = 32

const (
	// A prompt longer than promptFold lines is cut to promptHead: pasted logs
	// and specs run to hundreds, and the reply below them is what you came for.
	promptFold = 12
	promptHead = 8
	// factsMinText is the room a prompt keeps when the facts sit beside it.
	factsMinText = 24
)

// detail is how much of an agent's work the reader shows; t cycles it.
type detail int

const (
	detailNormal detail = iota // every turn and call; long prompts cut, tool output folded
	detailFull                 // everything, to the last line of output
	detailBrief                // prompts and final replies
)

func (d detail) next() detail { return (d + 1) % 3 }

func (d detail) String() string {
	return [...]string{"normal", "full", "brief"}[d]
}

// exchange is one prompt and everything up to the next one. Turns before the
// first prompt form an exchange without one.
type exchange struct {
	start, end     int    // message range, end exclusive
	number         int    // 1-based among prompts; 0 when there is no prompt
	top, line      int    // the doc lines it starts on: its day, if new, and its prompt
	prompt         string // the prompt on one line
	at             time.Time
	took           time.Duration
	tools          int
	added, removed int
}

// pasteMark stands on the line above pasted text, for the tags Claude Code puts
// around it.
const pasteMark = "[pasted]"

var (
	pasteOpen  = regexp.MustCompile(`\n*<pasted_content id="[^"]*">\n?`)
	pasteClose = regexp.MustCompile(`\s*</pasted_content(?: id="[^"]*")?>\n?`)
)

func markPastes(text string) string {
	return strings.TrimPrefix(pasteClose.ReplaceAllString(pasteOpen.ReplaceAllString(text, "\n"+pasteMark+"\n"), "\n"), "\n")
}

// promptPreviewRunes is enough of a prompt for any one-line rendering of it.
const promptPreviewRunes = 300

func splitExchanges(msgs []adapter.Message) []exchange {
	var out []exchange
	n := 0
	for i, m := range msgs {
		if m.Speaker == "You" || i == 0 {
			ex := exchange{start: i, at: m.At}
			if m.Speaker == "You" {
				n++
				ex.number = n
				text := strings.ReplaceAll(markPastes(adapter.Truncate(m.Text, promptPreviewRunes)), pasteMark, "")
				ex.prompt = strings.Join(strings.Fields(text), " ")
			}
			out = append(out, ex)
		}
		ex := &out[len(out)-1]
		ex.end = i + 1
		ex.tools += len(m.Tools)
		for _, c := range m.Tools {
			if !c.Failed {
				ex.added, ex.removed = ex.added+c.Added, ex.removed+c.Removed
			}
		}
		if !ex.at.IsZero() && m.At.After(ex.at) {
			ex.took = m.At.Sub(ex.at)
		}
	}
	return out
}

// transcript is a laid-out conversation.
type transcript struct {
	lines []string
	// plain is each line's visible text folded for search, less what is the
	// reader's own (dates, counts, fold notes), which must not match.
	plain []string
	// msgLine[i] is the line message i starts on. Messages hidden by brief
	// share the line that stands for them.
	msgLine []int
	// textLine[i] is where what message i says starts, below the work that led
	// up to it.
	textLine  []int
	exchanges []exchange
	// calls are the tool calls on the page, in order.
	calls []callSpan
	// cut marks the messages with more to show than is on the page.
	cut []bool
	// bodies is the wrapped text of each reply, the slow part of a render. It
	// depends only on the width and raw, so a change of detail reuses it.
	bodies []string
}

// spot is a line of the page by where it stands in the conversation, to be found
// again in another layout of it.
type spot struct {
	callRef // the call it is part of, or call -1 for what the message says
	// letters counts the letters and digits of that part above the line, -1 when
	// none has come yet; below is how far it is under the last line with any.
	letters, below int
	text           string
}

func countLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// spotOf places a line that belongs to message msg.
func (d transcript) spotOf(msg, line int) spot {
	s := spot{callRef: callRef{msg, -1}, letters: -1, text: d.plain[line]}
	from := d.textLine[msg]
	for _, c := range d.calls {
		if c.msg == msg && c.top <= line && (c.top >= from || from > line) {
			s.callRef, from = c.callRef, c.top
		}
	}
	s.below = line - from
	for i, seen := from, 0; i <= line; i++ {
		if n := countLetters(d.plain[i]); n > 0 {
			s.letters, s.below = seen, line-i
			seen += n
		}
	}
	return s
}

// lineOf finds a spot in this layout: the line with the same text nearest to
// where as many letters come before it, or that place itself. It stays within
// the call or the words the spot belongs to.
func (d transcript) lineOf(s spot) int {
	from := d.textLine[s.msg]
	if s.letters < 0 {
		from = d.msgLine[s.msg]
	}
	if s.call >= 0 {
		i := slices.IndexFunc(d.calls, func(c callSpan) bool { return c.callRef == s.callRef })
		if i < 0 {
			return d.msgLine[s.msg]
		}
		from = d.calls[i].top
	}
	to := d.partEnd(from)
	at := from
	for i, seen := from, 0; i < to && seen <= s.letters; i++ {
		if n := countLetters(d.plain[i]); n > 0 {
			at, seen = i, seen+n
		}
	}
	at = max(from, min(at+s.below, to-1))
	if s.text == "" {
		return at
	}
	for away := 0; at-away >= from || at+away < to; away++ {
		for _, i := range [2]int{at - away, at + away} {
			if i >= from && i < to && d.plain[i] == s.text {
				return i
			}
		}
	}
	return at
}

// partEnd is where the next call, or the next message's words, start.
func (d transcript) partEnd(from int) int {
	to := len(d.lines)
	for _, starts := range [][]int{d.msgLine, d.textLine} {
		if i := sort.SearchInts(starts, from+1); i < len(starts) {
			to = min(to, starts[i])
		}
	}
	if i := slices.IndexFunc(d.calls, func(c callSpan) bool { return c.top > from }); i >= 0 {
		to = min(to, d.calls[i].top)
	}
	return to
}

// transcriptOpts is what a layout depends on besides the messages.
type transcriptOpts struct {
	cli       string
	cwd, home string
	width     int
	raw       bool
	detail    detail
	// pane lays out for the preview pane, where the keys that unfold are the
	// reader's: it names v instead. earlier is how many messages it leaves out.
	pane    bool
	earlier int
	// open is how far the user opened a message with space: in normal the start
	// of what its calls returned, then all of it; in brief, shown at all.
	// openCalls are the calls opened one by one, with a click.
	open      map[int]int
	openCalls map[callRef]bool
	// reveal is a folded query: whatever hides a match of it is opened, or a
	// search would report nothing for text that is in the conversation.
	reveal string
}

// renderTranscript lays a conversation out. bodies are the replies already
// rendered for this width and raw; a blank one, or nil for all, is rendered.
func renderTranscript(t *Theme, msgs []adapter.Message, o transcriptOpts, bodies []string) transcript {
	inner := max(10, o.width-len(readerGutter)-markCol)
	bodies = renderBodies(t, msgs, bodies, inner, o.raw)
	w := &transcriptWriter{
		t: t, o: o, inner: inner, msgs: msgs,
		doc: transcript{bodies: bodies, msgLine: make([]int, len(msgs)), textLine: make([]int, len(msgs)), cut: make([]bool, len(msgs)), exchanges: splitExchanges(msgs)},
	}
	w.speakers = speakerCount(msgs)
	if o.earlier > 0 {
		w.chrome(textIndent + t.Faint.Render("… "+plural(o.earlier, "earlier message")+" · "+w.unfoldKey()))
	}
	for i := range w.doc.exchanges {
		w.exchange(&w.doc.exchanges[i])
	}
	return w.doc
}

func speakerCount(msgs []adapter.Message) int {
	seen := map[string]bool{}
	for _, m := range msgs {
		if m.Speaker != "You" {
			seen[m.Speaker] = true
		}
	}
	return len(seen)
}

type transcriptWriter struct {
	t        *Theme
	o        transcriptOpts
	inner    int
	msgs     []adapter.Message
	doc      transcript
	speakers int    // distinct reply speakers
	last     string // the reply speaker named last
	day      string
}

// text adds lines of conversation; chrome adds the reader's own.
func (w *transcriptWriter) text(lines ...string) {
	for _, l := range lines {
		w.add(l, l)
	}
}

func (w *transcriptWriter) chrome(l string) { w.add(l, "") }

// add puts a line on the page; said is the part of it that find looks in.
func (w *transcriptWriter) add(l, said string) {
	if l != "" {
		l = strings.TrimRight(readerGutter+l, " ")
	}
	w.doc.lines = append(w.doc.lines, l)
	plain := []rune(ansi.Strip(said))
	plain = plain[min(markCol, len(plain)):]
	w.doc.plain = append(w.doc.plain, search.Fold(unbarred(string(plain))))
}

// unbarred is a line without its indent and quote bars, so a phrase the wrap
// split still reads as one.
func unbarred(l string) string {
	for bar := true; bar; {
		l, bar = strings.CutPrefix(strings.TrimSpace(l), "│")
	}
	return l
}

// holds reports that the query is in text, which may break its lines elsewhere.
func (w *transcriptWriter) holds(text string) bool {
	if w.o.reveal == "" {
		return false
	}
	text = search.Fold(text)
	return strings.Contains(text, w.o.reveal) ||
		strings.Contains(w.o.reveal, " ") && strings.Contains(strings.Join(strings.Fields(text), " "), w.o.reveal)
}

// holdsDrawn is holds for lines already styled and wrapped.
func (w *transcriptWriter) holdsDrawn(lines []string) bool {
	if w.o.reveal == "" {
		return false
	}
	said := make([]string, len(lines))
	for i, l := range lines {
		said[i] = unbarred(ansi.Strip(l))
	}
	return w.holds(strings.Join(said, "\n"))
}

func (w *transcriptWriter) unfoldKey() string {
	if w.o.pane {
		return "v"
	}
	return "space"
}

func (w *transcriptWriter) line() int { return len(w.doc.lines) }

func (w *transcriptWriter) exchange(ex *exchange) {
	if w.line() > 0 {
		w.chrome("")
	}
	ex.top = w.line()
	if !ex.at.IsZero() {
		if day := ex.at.Local().Format("Mon Jan 2"); day != w.day {
			w.day = day
			w.chrome(textIndent + w.t.Faint.Render(day))
			w.chrome("")
		}
	}
	ex.line = w.line()

	if w.o.detail != detailBrief || w.opened(*ex) {
		for i := ex.start; i < ex.end; i++ {
			if i > ex.start {
				w.chrome("")
			}
			w.turn(i, *ex)
		}
		return
	}

	// Brief: the prompt, a count of the work, the last thing said.
	last := ex.end - 1
	i := ex.start
	if ex.number > 0 {
		w.message(i, *ex)
		i++
	}
	if between := last - i; between > 0 || ex.tools > 0 {
		if i > ex.start {
			w.chrome("")
		}
		for j := i; j < last; j++ {
			w.doc.msgLine[j], w.doc.textLine[j] = w.line(), w.line()
		}
		var parts []string
		if between > 0 {
			parts = append(parts, w.t.Faint.Render(plural(between, "message")))
		}
		if ex.tools > 0 {
			parts = append(parts, w.t.Faint.Render(plural(ex.tools, "call")))
		}
		if change := changeSize(w.t, ex.added, ex.removed); change != "" {
			parts = append(parts, change)
		}
		sep := w.t.Faint.Render(" · ")
		w.chrome(textIndent + w.t.Faint.Render("… ") + strings.Join(append(parts, w.t.Faint.Render(w.unfoldKey())), sep))
	}
	if last >= i {
		if w.line() > ex.line {
			w.chrome("")
		}
		w.message(last, *ex)
	}
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// opened reports that brief shows this exchange in full: the user opened it,
// or it hides a match.
func (w *transcriptWriter) opened(ex exchange) bool {
	for i := ex.start; i < ex.end; i++ {
		if w.o.open[i] > 0 {
			return true
		}
		shown := i == ex.end-1 || i == ex.start && ex.number > 0
		if !shown && w.holdsDrawn(strings.Split(w.doc.bodies[i], "\n")) || slices.ContainsFunc(w.msgs[i].Tools, w.revealed) {
			return true
		}
	}
	return false
}

// turn is a message with its calls, in the order things happened.
func (w *transcriptWriter) turn(i int, ex exchange) {
	m := w.msgs[i]
	top := w.line()
	w.tools(i, 0, m.Before)
	if m.Before > 0 && m.Text != "" {
		w.chrome("")
	}
	w.message(i, ex)
	w.doc.msgLine[i] = top
	if m.Before < len(m.Tools) && w.line() > top {
		w.chrome("")
	}
	w.tools(i, m.Before, len(m.Tools))
	if m.Note != "" {
		for _, l := range w.wrapped(w.t.Faint, w.inner)(onOneLine(m.Note)) {
			w.text(textIndent + l)
		}
	}
}

func (w *transcriptWriter) message(i int, ex exchange) {
	m := w.msgs[i]
	w.doc.msgLine[i], w.doc.textLine[i] = w.line(), w.line()
	if m.Speaker == "You" {
		w.prompt(i, ex)
		return
	}
	if w.speakers > 1 && m.Speaker != w.last {
		w.last = m.Speaker
		w.chrome(textIndent + w.t.CLI(w.o.cli).Render(speakerName(m.Speaker)))
	}
	w.text(replyBlock(w.t, w.o.cli, w.doc.bodies[i])...)
	if len(m.Text) > markdownBudget && !w.o.raw {
		w.chrome(textIndent + w.t.Faint.Render(fmt.Sprintf("(rendered raw — %s)", humanBytes(int64(len(m.Text))))))
	}
}

// prompt opens an exchange the way a shell line does: what you typed, and on
// the right edge of its first line when, how long it took and what it changed.
func (w *transcriptWriter) prompt(i int, ex exchange) {
	facts := w.facts(ex)
	reserve := ansi.StringWidth(facts) + 2
	if w.inner-reserve < factsMinText {
		facts, reserve = "", 0
	}
	lines := promptLines(markPastes(w.msgs[i].Text), w.inner, reserve)
	hidden := 0
	if !w.whole(i) && len(lines) > promptFold && !w.holdsDrawn(lines[promptHead-1:]) {
		lines, hidden = lines[:promptHead], len(lines)-promptHead
	}
	block := promptBlock(w.t, lines)
	if facts != "" {
		w.add(pad(block[0], markCol+w.inner-reserve+2)+facts, block[0])
		block = block[1:]
	}
	w.text(block...)
	if w.doc.cut[i] = hidden > 0; hidden > 0 {
		w.chrome(w.t.Cursor.Render("│") + " " + w.t.Faint.Render("… "+plural(hidden, "more line")+" · "+w.unfoldKey()))
	}
}

// promptLines wraps a prompt as typed, markdown being for model prose. Its
// first line leaves reserve cells free for the facts beside it.
func promptLines(text string, width, reserve int) []string {
	text = trimBlankLines(expandTabs(text))
	first, rest, more := strings.Cut(text, "\n")
	head, _, _ := strings.Cut(flow(first, width-reserve), "\n")
	if over := strings.TrimLeft(strings.TrimPrefix(first, head), " "); over != "" && more {
		rest = over + "\n" + rest
	} else if over != "" {
		rest, more = over, true
	}
	if !more {
		return []string{head}
	}
	return append([]string{head}, strings.Split(wrapTail(rest, width), "\n")...)
}

// wrapTail wraps what follows a prompt's first line, keeping its blank lines.
func wrapTail(text string, width int) string {
	return strings.TrimRight(flow(text, width), "\n ")
}

// facts is when an exchange was asked, how long the work took and the size of
// the change it made.
func (w *transcriptWriter) facts(ex exchange) string {
	var parts []string
	if !ex.at.IsZero() {
		parts = append(parts, w.t.Faint.Render(ex.at.Local().Format("15:04")))
	}
	if ex.took >= time.Second {
		parts = append(parts, w.t.Faint.Render(compactDuration(ex.took)))
	}
	if change := changeSize(w.t, ex.added, ex.removed); change != "" {
		parts = append(parts, change)
	}
	return strings.Join(parts, w.t.Faint.Render(" · "))
}

// whole reports that nothing of prompt i is cut.
func (w *transcriptWriter) whole(i int) bool {
	return w.o.detail == detailFull || w.o.open[i] > 0
}

func speakerName(s string) string {
	if s == "" {
		return "Assistant"
	}
	return s
}

// compactDuration writes a duration to the precision a reader cares about.
func compactDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		if m := int(d.Minutes()) % 60; m > 0 {
			return fmt.Sprintf("%dh%02dm", int(d.Hours()), m)
		}
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// renderBodies wraps every reply to the text column. A long session is split
// between workers.
func renderBodies(t *Theme, msgs []adapter.Message, have []string, inner int, raw bool) []string {
	out := make([]string, len(msgs))
	copy(out, have)
	var todo []int
	for i, m := range msgs {
		if out[i] == "" && m.Speaker != "You" && m.Text != "" {
			todo = append(todo, i)
		}
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), (len(todo)+bodiesPerWorker-1)/bodiesPerWorker) {
		wg.Go(func() {
			for n := int(next.Add(1)) - 1; n < len(todo); n = int(next.Add(1)) - 1 {
				out[todo[n]] = renderReply(t, msgs[todo[n]].Text, inner, raw)
			}
		})
	}
	wg.Wait()
	return out
}

// carryBodies moves the rendered replies of a conversation to a fresh read of
// it, matched by anchor; the ones that changed stay blank.
func carryBodies(old []adapter.Message, bodies []string, fresh []adapter.Message) []string {
	at := make(map[string]int, len(old))
	for i, m := range old {
		at[m.Anchor] = i
	}
	out := make([]string, len(fresh))
	for i, m := range fresh {
		if j, ok := at[m.Anchor]; ok && old[j].Text == m.Text {
			out[i] = bodies[j]
		}
	}
	return out
}

// renderReply renders model prose as markdown, or only wraps it when raw, over
// budget or more than a parser can take.
func renderReply(t *Theme, text string, width int, raw bool) (out string) {
	// In a worker a panic is out of bubbletea's reach and takes the terminal with it.
	defer func() {
		if recover() != nil {
			out = wrapPlain(text, width)
		}
	}()
	if raw || len(text) > markdownBudget {
		return wrapPlain(text, width)
	}
	return renderMarkdown(t, text, width)
}

func wrapPlain(text string, width int) string {
	return trimBlankLines(flow(text, width))
}

// promptBlock sets a prompt off from the replies with a bar down its edge.
func promptBlock(t *Theme, lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		mark := "│"
		if i == 0 {
			mark = "❯"
		}
		style := t.Text
		if l == pasteMark {
			style = t.Faint
		}
		out[i] = t.Cursor.Render(mark) + " " + style.Render(strings.TrimRight(l, " "))
	}
	return out
}

func replyBlock(t *Theme, cliID, body string) []string {
	if body == "" {
		return nil
	}
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		if i == 0 {
			lines[i] = t.CLI(cliID).Render("●") + " " + l
		} else {
			lines[i] = textIndent + l
		}
	}
	return lines
}

// summary is a call's one line with the session's own directory taken out of
// it: every path in an agent's log starts with the same forty characters.
func (w *transcriptWriter) summary(c adapter.ToolCall) string {
	s := c.Summary
	if s == "" {
		s = strings.Join(c.Files, ", ")
	}
	return shortPaths(strings.Join(strings.Fields(s), " "), w.o.cwd, w.o.home)
}

func shortPaths(s, cwd, home string) string {
	if cwd != "" && cwd != "/" && cwd != home {
		s = strings.TrimPrefix(s, "cd "+cwd+" && ")
		s = strings.TrimPrefix(s, "cd "+cwd+"; ")
		s = replaceDir(s, cwd+"/", "")
	}
	if home != "" && home != "/" {
		s = replaceDir(s, home+"/", "~/")
	}
	return s
}

// replaceDir puts to in place of dir where a path starts with it, not where dir
// is the middle of a longer one: /private/tmp/x is not in /tmp.
func replaceDir(s, dir, to string) string {
	var b strings.Builder
	done := 0
	for at := 0; ; {
		i := strings.Index(s[at:], dir)
		if i < 0 {
			return b.String() + s[done:]
		}
		i += at
		at = i + len(dir)
		if before, n := utf8.DecodeLastRuneInString(s[:i]); n > 0 &&
			(unicode.IsLetter(before) || unicode.IsDigit(before) || strings.ContainsRune("_-.~/})*", before)) {
			continue
		}
		b.WriteString(s[done:i] + to)
		done = at
	}
}

// tildePath is a directory with the home abbreviated.
func tildePath(p, home string) string {
	if home == "" || home == "/" {
		return p
	}
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+"/"); ok {
		return "~/" + rest
	}
	return p
}

func blankLine(l string) bool { return strings.TrimSpace(ansi.Strip(l)) == "" }

// trimBlankLines drops leading and trailing lines with nothing visible on them.
func trimBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	for len(lines) > 0 && blankLine(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blankLine(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// expandTabs turns tabs into spaces before wrapping: the terminal widens a tab
// to its next stop, so a wrap that counted it as one cell overflows the pane.
func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		var b strings.Builder
		col := 0
		for _, c := range l {
			if c == '\t' {
				n := 4 - col%4
				b.WriteString(strings.Repeat(" ", n))
				col += n
				continue
			}
			b.WriteRune(c)
			col++
		}
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}

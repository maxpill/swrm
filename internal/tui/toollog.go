// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
)

// verbCol fits the longest verb; a call's own text starts after it and a gap.
const (
	verbCol    = 6
	callIndent = textIndent + "        "
)

// How many lines of each thing a call shows: as listed, opened once, and then
// all of them (-1).
var (
	diffLimit   = [...]int{10, 24, -1}
	newLimit    = [...]int{4, 24, -1} // a new file, all of it additions
	errorLimit  = [...]int{6, 12, -1}
	outputLimit = [...]int{0, 12, -1}
	planLimit   = [...]int{24, -1, -1}
)

// toolVerbs says what a call does in one word, whatever its CLI names it. Any
// other tool goes by its own name.
var toolVerbs = func() map[string]string {
	out := map[string]string{}
	for verb, names := range map[string]string{
		"run":    "bash shell exec exec_command run_command local_shell shell_command monitor",
		"read":   "read read_file view_file view_image list_dir list",
		"edit":   "edit multiedit notebookedit edit_file replace_file_content apply_patch patch",
		"write":  "write write_file write_to_file",
		"search": "grep glob grep_search find_by_name codebase_search",
		"web":    "websearch webfetch web_search search_web read_url_content",
		"agent":  "agent task spawn_agent",
		"ask":    "askuserquestion question request_user_input request_user_input_async",
		"plan":   "exitplanmode",
		"skill":  "skill",
	} {
		for n := range strings.FieldsSeq(names) {
			out[n] = verb
		}
	}
	return out
}()

func verbOf(c adapter.ToolCall) string {
	if v, ok := toolVerbs[strings.ToLower(c.Name)]; ok {
		return v
	}
	if strings.HasPrefix(c.Name, "mcp__") {
		return c.Name[strings.LastIndex(c.Name, "__")+2:]
	}
	return c.Name
}

// callRef names a tool call: the message it belongs to and its place there.
type callRef struct{ msg, call int }

// callSpan is the doc lines a call takes, end exclusive.
type callSpan struct {
	callRef
	top, end int
}

// tools draws some of a turn's calls, each on a line of its own with what it
// changed, why it failed or what it asked below.
func (w *transcriptWriter) tools(msg, from, to int) {
	for i := from; i < to; i++ {
		c, top := w.msgs[msg].Tools[i], w.line()
		w.call(msg, c, w.level(msg, i))
		w.doc.calls = append(w.doc.calls, callSpan{callRef{msg, i}, top, w.line()})
		if i+1 < to && (c.Plan != "" || len(c.Questions) > 0) {
			w.chrome("")
		}
	}
}

// level is how far a call is opened: an index into the limits above.
func (w *transcriptWriter) level(msg, call int) int {
	switch {
	case w.o.detail == detailFull, w.o.openCalls[callRef{msg, call}]:
		return 2
	case w.o.detail == detailBrief:
		return 0
	}
	return min(2, w.o.open[msg])
}

// revealed reports that the query is in something the call says or returned.
func (w *transcriptWriter) revealed(c adapter.ToolCall) bool {
	return w.saysQuery(c) || w.holds(c.Output)
}

// saysQuery is revealed without the output.
func (w *transcriptWriter) saysQuery(c adapter.ToolCall) bool {
	if w.o.reveal == "" {
		return false
	}
	said := []string{w.callText(c), w.summary(c), shortPaths(c.Command, w.o.cwd, w.o.home), c.Plan, c.Diff, c.Error}
	for _, q := range c.Questions {
		said = append(said, q.Text, q.Answer)
	}
	return slices.ContainsFunc(said, w.holds)
}

func (w *transcriptWriter) call(msg int, c adapter.ToolCall, level int) {
	width := w.inner + markCol - len(callIndent)
	dim := w.wrapped(w.t.Dim, width)
	clipped := w.headline(msg, c, level, width)
	asked := len(c.Questions) > 0
	if asked {
		w.questions(c.Questions, width)
	} else {
		w.command(msg, c, level, clipped, width)
	}
	if c.Plan != "" {
		w.plan(msg, c.Plan, level)
	}
	limit := diffLimit[level]
	if verbOf(c) == "write" && c.Removed == 0 {
		limit = newLimit[level]
	}
	w.block(msg, c.Diff, limit, false, func(l string) []string { return w.diffLine(l, width) })
	switch {
	case c.Failed, asked && c.Questions[0].Answer == "":
		w.block(msg, c.Error, errorLimit[level], c.Failed, dim)
		w.block(msg, c.Output, errorLimit[level], c.Failed, dim)
	case c.Output == "":
	case c.Diff != "" || c.Plan != "" || asked:
		// "The file has been updated" under its own diff says nothing, nor does
		// an approval or an answer, which repeats what was asked.
		if !w.saysQuery(c) && w.holds(c.Output) {
			w.block(msg, c.Output, -1, false, dim)
		}
	case level == 0 && !w.holds(c.Output):
		w.doc.cut[msg] = true
	default:
		w.block(msg, c.Output, outputLimit[level], false, dim)
	}
}

// command is the line behind a call's label: on one line under a failure, as it
// was written once the call is open or holds the query.
func (w *transcriptWriter) command(msg int, c adapter.ToolCall, level int, clipped bool, width int) {
	text := w.summary(c)
	if len(c.Files) > 0 || text == "" || c.Label == "" && !clipped && (c.Command == "" || c.Command == c.Summary) {
		return
	}
	whole := text
	if c.Command != "" {
		whole = shortPaths(c.Command, w.o.cwd, w.o.home)
	}
	if level == 0 && !w.holds(whole) {
		w.doc.cut[msg] = true
		if c.Failed && c.Label != "" {
			w.text(callIndent + w.t.Dim.Render(clip(prompted(c, text), width)))
		}
		return
	}
	w.block(msg, prompted(c, whole), outputLimit[level], false, w.wrapped(w.t.Dim, width))
}

// prompted marks a shell command as one.
func prompted(c adapter.ToolCall, command string) string {
	if verbOf(c) == "run" {
		return "$ " + command
	}
	return command
}

// headline is a call's own line: the verb, what it was for and, on the right
// edge, the size of the change or the mark of a failure. It reports whether the
// text was cut.
func (w *transcriptWriter) headline(msg int, c adapter.ToolCall, level, width int) (clipped bool) {
	verb, mark := verbOf(c), changeSize(w.t, c.Added, c.Removed)
	if c.Failed {
		mark = w.t.Err.Render("✗")
	}
	said, style := w.callText(c), w.t.Dim
	var more []string
	lead := textIndent + w.t.Faint.Render(pad(clip(verb, w.inner/2), verbCol)) + "  "
	room := markCol + w.inner - ansi.StringWidth(lead)
	if mark != "" {
		room -= ansi.StringWidth(mark) + 2
	}
	if len(c.Questions) > 0 {
		lines := strings.Split(renderReply(w.t, c.Questions[0].Text, min(width, room), w.o.raw), "\n")
		said, more, style = lines[0], lines[1:], lipgloss.NewStyle()
	}
	shown := clip(said, room)
	line := lead + style.Render(shown)
	if mark != "" {
		line = pad(line, markCol+w.inner-ansi.StringWidth(mark)) + mark
	}
	w.add(line, textIndent+shown)
	for _, l := range more {
		w.text(callIndent + l)
	}
	if clipped = shown != said; clipped && (len(c.Files) > 0 || c.Label != "") {
		if level > 0 || w.holds(said) && !w.holds(shown) {
			w.block(msg, said, -1, false, w.wrapped(w.t.Dim, width))
		} else {
			w.doc.cut[msg] = true
		}
	}
	return clipped
}

// callText names a call by what it was for: the files it changed, the agent's
// own words, else its argument.
func (w *transcriptWriter) callText(c adapter.ToolCall) string {
	return callText(c, w.o.cwd, w.o.home)
}

func callText(c adapter.ToolCall, cwd, home string) string {
	switch {
	case len(c.Files) > 0:
		return shortPaths(strings.Join(c.Files, ", "), cwd, home)
	case c.Label != "":
		return c.Label
	}
	return shortPaths(strings.Join(strings.Fields(c.Summary), " "), cwd, home)
}

// questions draws what the agent asked and what you answered. The first
// question is the headline.
func (w *transcriptWriter) questions(qs []adapter.Question, width int) {
	for i, q := range qs {
		if i > 0 {
			w.chrome("")
			for l := range strings.SplitSeq(renderReply(w.t, q.Text, width, w.o.raw), "\n") {
				w.text(callIndent + l)
			}
		}
		if q.Answer == "" {
			continue
		}
		mark := w.t.Cursor.Render("❯") + " "
		for l := range strings.SplitSeq(wrapPlain(q.Answer, width-2), "\n") {
			w.text(callIndent + mark + w.t.Text.Render(l))
			mark = "  "
		}
	}
}

// plan sets a plan out as the prose it is.
func (w *transcriptWriter) plan(msg int, text string, level int) {
	lines := strings.Split(renderReply(w.t, text, w.inner, w.o.raw), "\n")
	limit, hidden := planLimit[level], 0
	if limit >= 0 && len(lines) > limit+1 && !w.holdsDrawn(lines) {
		lines, hidden = lines[:limit], len(lines)-limit
	}
	w.chrome("")
	for _, l := range lines {
		w.text(textIndent + l)
	}
	if hidden > 0 {
		w.more(msg, textIndent, hidden)
	}
}

// more says what a call leaves out. In brief space folds the exchange instead of
// opening the call, so no key is named.
func (w *transcriptWriter) more(msg int, indent string, hidden int) {
	w.doc.cut[msg] = true
	note := "… " + plural(hidden, "more line")
	if w.o.detail != detailBrief {
		note += " · " + w.unfoldKey()
	}
	w.chrome(indent + w.t.Faint.Render(note))
}

// block draws text under a call, cut to limit lines (-1 for all, as it is when
// the query is in it): the first ones, or the last for a failure, whose reason
// comes at the end. Only what is shown is wrapped, since an output runs to
// hundreds of lines.
func (w *transcriptWriter) block(msg int, text string, limit int, tail bool, draw func(string) []string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if limit >= 0 && w.holds(text) {
		limit = -1
	}
	src := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(src) == limit+1 {
		limit++
	}
	hidden := 0
	cut := func(lines []string) []string {
		over := len(lines) - limit
		if limit < 0 || over <= 0 {
			return lines
		}
		hidden += over
		if tail {
			return lines[over:]
		}
		return lines[:limit]
	}
	var lines []string
	for _, l := range cut(src) {
		lines = append(lines, draw(l)...)
	}
	lines = cut(lines)
	if hidden > 0 && tail {
		w.more(msg, callIndent, hidden)
	}
	for _, l := range lines {
		w.text(callIndent + l)
	}
	if hidden > 0 && !tail {
		w.more(msg, callIndent, hidden)
	}
}

func (w *transcriptWriter) wrapped(style lipgloss.Style, width int) func(string) []string {
	return func(l string) []string {
		lines := strings.Split(flow(l, width), "\n")
		for i := range lines {
			lines[i] = style.Render(lines[i])
		}
		return lines
	}
}

// diffLine colours a line of a ToolCall.Diff. A wrapped one keeps its sign once.
func (w *transcriptWriter) diffLine(l string, width int) []string {
	if file, ok := strings.CutPrefix(l, "*** "); ok {
		return []string{w.t.Dim.Render(clip(shortPaths(file, w.o.cwd, w.o.home), width))}
	}
	if l == "@@" {
		return []string{w.t.Faint.Render("⋯")}
	}
	sign, style := "  ", w.t.Dim
	switch {
	case strings.HasPrefix(l, "+"):
		sign, style = "+ ", w.t.Good
	case strings.HasPrefix(l, "-"):
		sign, style = "- ", w.t.Err
	}
	if l != "" && strings.ContainsRune("+- ", rune(l[0])) {
		l = l[1:]
	}
	lines := strings.Split(flow(l, width-2), "\n")
	for i := range lines {
		lines[i] = style.Render(sign + lines[i])
		sign = "  "
	}
	return lines
}

// changeSize is "+7 −2", blank for no change.
func changeSize(t *Theme, added, removed int) string {
	var parts []string
	if added > 0 {
		parts = append(parts, t.Good.Render(fmt.Sprintf("+%d", added)))
	}
	if removed > 0 {
		parts = append(parts, t.Err.Render(fmt.Sprintf("−%d", removed)))
	}
	return strings.Join(parts, " ")
}

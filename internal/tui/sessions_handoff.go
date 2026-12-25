// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/handoff"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/tablaunch"
)

// handoffListWidth is the target column beside the preview pane.
const handoffListWidth = 34

// handoffState is the modal behind `c`: where the conversation continues, and
// a preview of what that target will get. The target list is the new-chat
// one — vendor CLIs plus every resolved variant — grouped by CLI. Everything
// the preview needs (the transcript, installed versions, the variant env) is
// read by commands; Update and View only arrange what has landed.
type handoffState struct {
	sess    adapter.Session
	dir     string          // where swrm started: used when the session's own folder is gone
	all     []newChatTarget // every target the session can go to
	targets []newChatTarget // all, narrowed by the filter
	idx     int

	loaded    bool
	msgs      []adapter.Message
	installed map[string]adapter.Detection
	canFork   bool // the source CLI can fork this session; read by the loader
	loadErr   error

	preview    *handoff.Preview
	previewFor string
	previewErr error

	summary     string
	summaryBy   string
	summarizing bool
	cancelSum   context.CancelFunc
	sumGen      int // bumped on each s and on cancel; older summaries are dropped

	note    textinput.Model
	noting  bool
	filter  textinput.Model
	finding bool
	full    *viewport.Model // the whole text the model gets, behind p

	msg string
}

func (h *handoffState) current() (newChatTarget, bool) {
	if h == nil || h.idx < 0 || h.idx >= len(h.targets) {
		return newChatTarget{}, false
	}
	return h.targets[h.idx], true
}

// currentPreview is the preview worked out for the selected target, nil
// while it is still on its way.
func (h *handoffState) currentPreview() *handoff.Preview {
	t, ok := h.current()
	if !ok || h.previewFor != t.id || h.previewErr != nil {
		return nil
	}
	return h.preview
}

// busy reports whether the picker is waiting on something it shows a spinner
// for: the conversation, a summary, or the selected target's preview.
func (h *handoffState) busy() bool {
	if !h.loaded || h.summarizing {
		return true
	}
	t, ok := h.current()
	return ok && h.loadErr == nil && h.unusable(t) == "" && h.previewFor != t.id
}

// target is the picker entry's label.
func (h *handoffState) target() string {
	t, _ := h.current()
	return t.label
}

func (h *handoffState) cli() string {
	t, _ := h.current()
	return t.cli
}

// selectTarget moves the picker to the entry with the given id. Returns false
// if no entry matches so test fixtures don't silently no-op.
func (h *handoffState) selectTarget(id string) bool {
	for i, t := range h.targets {
		if t.id == id {
			h.idx = i
			return true
		}
	}
	return false
}

// standard reports whether a picker entry is its CLI's standard variant: one
// with no environment of its own, so the same CLI can fork instead of copy.
func (t newChatTarget) standard() bool {
	return len(t.env) == 0 && (t.variant == "" || t.variant == "standard")
}

// mode is how the conversation would reach t, without I/O: the loader settles canFork.
func (h *handoffState) mode(t newChatTarget) handoff.Mode {
	a, ok := adapter.ByID(t.cli)
	if !ok {
		return handoff.ModePrompt
	}
	if h.canFork && t.cli == h.sess.CLI && t.standard() {
		return handoff.ModeFork
	}
	return handoff.Plan(h.sess, a, false).Mode
}

// unusable says why enter would not launch t, "" when it would.
func (h *handoffState) unusable(t newChatTarget) string {
	if t.err != nil {
		return t.err.Error()
	}
	if h.installed != nil {
		if d, ok := h.installed[t.cli]; !ok || !d.Installed {
			return "not installed"
		}
	}
	return ""
}

// handoffTargets filters the shared new-chat list down to what can receive
// sess, grouped by CLI in registry order. The profile the session already
// lives in is left out; the source CLI's standard entry stays, as a fork.
func handoffTargets(all []newChatTarget, sess adapter.Session) []newChatTarget {
	own := ""
	if sess.Account != "" {
		own = fmt.Sprintf("account:%s:%s", sess.CLI, sess.Account)
	}
	var order []string
	byCLI := map[string][]newChatTarget{}
	for _, t := range all {
		if own != "" && t.id == own {
			continue
		}
		if _, ok := byCLI[t.cli]; !ok {
			order = append(order, t.cli)
		}
		byCLI[t.cli] = append(byCLI[t.cli], t)
	}
	out := make([]newChatTarget, 0, len(all))
	for _, cli := range order {
		out = append(out, byCLI[cli]...)
	}
	return out
}

func (s *sessionsScreen) setNote(note string) {
	s.note = note
	if s.reader != nil {
		s.reader.note = note
	}
}

func (s *sessionsScreen) startHandoff(sess adapter.Session) tea.Cmd {
	src, ok := adapter.ByID(sess.CLI)
	if !ok || !src.Capabilities().StructuredTranscript {
		s.setNote(sess.CLI + " sessions cannot be handed off")
		return nil
	}
	s.exportPicker = nil
	note := newTextInput(s.t, "a first message for the target (optional)")
	filter := newTextInput(s.t, "filter targets")
	note.CharLimit = 0
	h := &handoffState{sess: sess, dir: s.workDir, note: note, filter: filter}
	h.fitNote(s.width)
	h.all = handoffTargets(s.newChatTargets, sess)
	h.targets = h.all
	s.handoff = h
	s.preselect()
	return tea.Batch(s.spin.Tick, handoffLoadCmd(sess))
}

// preselect puts the cursor on the target used last, else on the first usable
// one in another CLI — the usual reason to hand off is to leave this one.
func (s *sessionsScreen) preselect() {
	h := s.handoff
	if s.lastHandoff != "" && h.selectTarget(s.lastHandoff) {
		if t, _ := h.current(); h.unusable(t) == "" {
			return
		}
	}
	for i, t := range h.targets {
		if t.cli != h.sess.CLI && h.unusable(t) == "" {
			h.idx = i
			return
		}
	}
	h.idx = 0
}

// refreshHandoffTargets re-reads the list into an open picker once the
// resolved variants land, keeping the selection where it was.
func (s *sessionsScreen) refreshHandoffTargets() tea.Cmd {
	h := s.handoff
	if h == nil {
		return nil
	}
	cur, _ := h.current()
	h.all = handoffTargets(s.newChatTargets, h.sess)
	h.applyFilter()
	if !h.selectTarget(cur.id) {
		s.preselect()
	}
	return s.handoffPreviewCmd()
}

func (h *handoffState) applyFilter() {
	q := strings.ToLower(strings.TrimSpace(h.filter.Value()))
	h.targets = h.targets[:0:0]
	for _, t := range h.all {
		if q == "" || strings.Contains(strings.ToLower(t.label), q) || strings.Contains(t.cli, q) {
			h.targets = append(h.targets, t)
		}
	}
	if h.idx >= len(h.targets) {
		h.idx = max(0, len(h.targets)-1)
	}
}

type handoffLoadedMsg struct {
	key       string
	msgs      []adapter.Message
	installed map[string]adapter.Detection
	canFork   bool
	err       error
}

type handoffPreviewMsg struct {
	key, target, summary, note string
	preview                    handoff.Preview
	err                        error
}

type handoffSummaryMsg struct {
	key, target, summary, by string
	gen                      int
	err                      error
}

type handoffErrMsg struct{ err error }

// handoffLoadCmd reads the conversation and which CLIs are installed once,
// when the picker opens.
func handoffLoadCmd(sess adapter.Session) tea.Cmd {
	return func() tea.Msg {
		ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		out := handoffLoadedMsg{key: session.Key(sess)}
		src, ok := adapter.ByID(sess.CLI)
		if !ok {
			out.err = fmt.Errorf("no adapter for %s", sess.CLI)
			return out
		}
		out.msgs, out.err = src.Messages(ctx, sess)
		dctx, cancel := context.WithTimeout(ctx, detectTimeout)
		defer cancel()
		out.installed = adapter.DetectAll(dctx, adapter.All())
		_, dirErr := os.Stat(sess.Cwd) // a fork resumes in the session's own folder
		out.canFork = handoff.Plan(sess, src, true).Mode == handoff.ModeFork && (sess.Cwd == "" || dirErr == nil)
		return out
	}
}

func (h *handoffState) request(t newChatTarget) handoff.Request {
	src, _ := adapter.ByID(h.sess.CLI)
	name := h.sess.CLI
	if src != nil {
		name = src.Info().DisplayName
	}
	return handoff.Request{
		Session: h.sess, Dir: h.dir, Source: name, Msgs: h.msgs,
		Target: handoff.Target{CLI: t.cli, Variant: t.variant, Env: t.env},
		Note:   strings.TrimSpace(h.note.Value()), Summary: h.summary, SummaryBy: h.summaryBy,
		Version: h.installed[t.cli].Version, Now: time.Now(),
	}
}

// handoffPreviewCmd works out what the selected target would get. It resolves
// the variant, so it runs as a command; the result is tagged with what it was
// for and dropped if the picker has moved on.
func (s *sessionsScreen) handoffPreviewCmd() tea.Cmd {
	h := s.handoff
	if h == nil || !h.loaded || h.loadErr != nil {
		return nil
	}
	t, ok := h.current()
	if !ok {
		return nil
	}
	req := h.request(t)
	key := session.Key(h.sess)
	return tea.Batch(s.spin.Tick, func() tea.Msg {
		p, err := handoff.PreviewOf(req)
		return handoffPreviewMsg{key: key, target: t.id, summary: req.Summary, note: req.Note, preview: p, err: err}
	})
}

func (s *sessionsScreen) handoffSummaryCmd(ctx context.Context) tea.Cmd {
	h := s.handoff
	t, _ := h.current()
	req := h.request(t)
	key, gen := session.Key(h.sess), h.sumGen
	return func() tea.Msg {
		sum, err := handoff.Summarize(ctx, req)
		return handoffSummaryMsg{key: key, target: t.id, summary: sum, by: t.label, gen: gen, err: err}
	}
}

// updateHandoffMsg handles the picker's command results.
func (s *sessionsScreen) updateHandoffMsg(msg tea.Msg) tea.Cmd {
	h := s.handoff
	switch msg := msg.(type) {
	case handoffLoadedMsg:
		if h == nil || msg.key != session.Key(h.sess) {
			return nil
		}
		h.loaded, h.msgs, h.installed, h.canFork, h.loadErr = true, msg.msgs, msg.installed, msg.canFork, msg.err
		if t, _ := h.current(); h.unusable(t) != "" {
			s.preselect()
		}
		return s.handoffPreviewCmd()
	case handoffPreviewMsg:
		t, ok := h.current()
		if h == nil || !ok || msg.key != session.Key(h.sess) || msg.target != t.id || msg.summary != h.summary || msg.note != strings.TrimSpace(h.note.Value()) {
			return nil
		}
		p := msg.preview
		h.preview, h.previewFor, h.previewErr = &p, msg.target, msg.err
		return nil
	case handoffSummaryMsg:
		if h == nil || msg.key != session.Key(h.sess) || !h.summarizing || msg.gen != h.sumGen {
			return nil
		}
		h.summarizing, h.cancelSum = false, nil
		if msg.err != nil {
			h.msg = "no summary: " + msg.err.Error()
			return nil
		}
		h.summary, h.summaryBy, h.msg = msg.summary, msg.by, ""
		return s.handoffPreviewCmd()
	}
	return nil
}

func (s *sessionsScreen) updateHandoff(msg tea.KeyMsg) tea.Cmd {
	h := s.handoff
	if h.full != nil {
		if msg.Type == tea.KeyEscape || msg.String() == "p" || msg.String() == "q" {
			h.full = nil
			return nil
		}
		vp, cmd := h.full.Update(msg)
		h.full = &vp
		return cmd
	}
	if h.noting {
		switch msg.Type {
		case tea.KeyEnter, tea.KeyEscape:
			h.noting = false
			h.note.Blur()
			return s.handoffPreviewCmd()
		}
		var cmd tea.Cmd
		h.note, cmd = h.note.Update(msg)
		return cmd
	}
	if h.finding {
		switch msg.Type {
		case tea.KeyEnter:
			h.finding = false
			h.filter.Blur()
			return nil
		case tea.KeyEscape:
			h.finding = false
			h.filter.Blur()
			h.filter.SetValue("")
			h.applyFilter()
			return s.handoffPreviewCmd()
		case tea.KeyUp, tea.KeyDown:
		default:
			var cmd tea.Cmd
			h.filter, cmd = h.filter.Update(msg)
			h.applyFilter()
			return tea.Batch(cmd, s.handoffPreviewCmd())
		}
	}

	n := len(h.targets)
	switch {
	case key.Matches(msg, s.keys.Up) && n > 0:
		h.idx = ((h.idx - 1) + n) % n
		h.msg = ""
		return s.handoffPreviewCmd()
	case key.Matches(msg, s.keys.Down) && n > 0:
		h.idx = (h.idx + 1) % n
		h.msg = ""
		return s.handoffPreviewCmd()
	case msg.String() == "i":
		h.noting = true
		return h.note.Focus()
	case msg.String() == "/":
		h.finding = true
		return h.filter.Focus()
	case msg.String() == "p":
		if h.currentPreview() == nil {
			if h.busy() {
				h.msg = "still working out what " + h.target() + " gets"
			}
			return nil
		}
		vp := viewport.New(0, 0)
		h.full = &vp
		h.resizeFull(s.width, s.height)
	case msg.String() == "s":
		t, ok := h.current()
		p := h.currentPreview()
		switch {
		case !ok || h.summarizing:
		case p == nil && h.busy():
			h.msg = "still reading the conversation"
		case p == nil:
			// The pane already says why there is no preview.
		case p.Omitted == 0:
			h.msg = "every turn is carried verbatim — nothing to summarize"
		case h.unusable(t) != "":
			h.msg = t.label + " cannot summarize: " + h.unusable(t)
		default:
			ctx, cancel := context.WithCancel(context.Background())
			h.summarizing, h.cancelSum, h.msg = true, cancel, ""
			h.sumGen++
			return tea.Batch(s.handoffSummaryCmd(ctx), s.spin.Tick)
		}
	case msg.Type == tea.KeyEnter:
		t, ok := h.current()
		switch {
		case !ok:
		case h.unusable(t) != "":
			h.msg = fmt.Sprintf("%s is not usable: %s", t.label, h.unusable(t))
		case !h.loaded:
			h.msg = "still reading the conversation"
		case h.loadErr != nil:
			h.msg = "cannot read the conversation: " + h.loadErr.Error()
		case h.summarizing:
			h.msg = "the summary is still being written — esc stops it"
		default:
			s.handoff = nil
			s.lastHandoff = t.id
			s.setNote("handing off…")
			return s.bg.settled(s.bg.track(handoffCmd(h.request(t), t.id, s.newTab)))
		}
	case msg.Type == tea.KeyEscape || msg.String() == "q":
		if h.summarizing {
			h.cancelSum()
			h.summarizing, h.cancelSum, h.msg = false, nil, "summary stopped"
			h.sumGen++
			return nil
		}
		s.handoff = nil
	}
	return nil
}

// handoffCmd prepares the target — writing its session when it can hold one —
// and opens it in a new tab, or without tab hands back the same resumeMsg →
// exec path a resume takes, budget guard included. The target is remembered
// for next time.
func handoffCmd(req handoff.Request, targetID string, tab bool) tea.Cmd {
	return func() tea.Msg {
		res, err := handoff.Run(context.Background(), req)
		if err != nil {
			return handoffErrMsg{err}
		}
		_ = config.UpdateUIState(func(st *config.UIState) { st.LastHandoffTarget = targetID })
		if !tab {
			return resumeMsg{cli: req.Target.CLI, env: res.Env, spec: res.Spec, undo: func() { unseed(res, req.Target.CLI) }}
		}
		warning, launchErr := openTab(req.Target.CLI, req.Target.Variant, res.Spec, res.Env)
		written := res.Seeded != nil && !undoSeedIfBlocked(res, req.Target.CLI, launchErr)
		return tabLaunchDoneMsg{cli: req.Target.CLI, spec: res.Spec, env: res.Env, warning: warning, err: launchErr, written: written}
	}
}

// undoSeedIfBlocked removes the session handoff.Run wrote when a guard then
// refused the launch, since nothing will open it, and reports whether it did.
// Any other launch failure keeps it: the manual command resumes it.
func undoSeedIfBlocked(res handoff.Result, cli string, err error) bool {
	var blocked tablaunch.BlockedError
	return errors.As(err, &blocked) && unseed(res, cli)
}

// unseed removes the session handoff.Run wrote, and reports whether it did.
func unseed(res handoff.Result, cli string) bool {
	if res.Seeded == nil {
		return false
	}
	a, ok := adapter.ByID(cli)
	if !ok {
		return false
	}
	sd, ok := a.(adapter.Seeder)
	if !ok {
		return false
	}
	return sd.Unseed(context.Background(), *res.Seeded, res.Env) == nil
}

func (h *handoffState) View(f Frame, spin string) string {
	t := f.T
	if h.full != nil {
		return "  " + t.Title.Render("what the target gets") + t.Dim.Render(" · ↑/↓ scroll · esc back") + "\n\n" + h.full.View()
	}
	title := strings.Join(strings.Fields(h.sess.Title), " ")
	if title == "" {
		title = "untitled session"
	}
	head := "  " + t.Title.Render(clip(fmt.Sprintf("continue %q", title), max(10, f.Width-30))) +
		t.Dim.Render(" · "+h.sess.CLI)

	var body string
	if f.Width >= 100 {
		list := h.listView(t, handoffListWidth, h.listRows(f, 0))
		pane := h.paneView(t, spin, f.Width-handoffListWidth-3)
		rows := max(lipgloss.Height(list), lipgloss.Height(pane))
		sep := t.Faint.Render(strings.TrimSuffix(strings.Repeat(" │ \n", rows), "\n"))
		body = lipgloss.JoinHorizontal(lipgloss.Top, list, sep, pane)
	} else {
		pane := h.paneView(t, spin, max(20, f.Width-4))
		body = h.listView(t, f.Width, h.listRows(f, lipgloss.Height(pane)+2)) + "\n\n" + lipgloss.NewStyle().PaddingLeft(2).Render(pane)
	}

	var b strings.Builder
	b.WriteString(head + "\n\n" + body + "\n")
	if h.finding || h.filter.Value() != "" {
		b.WriteString("\n  " + t.Dim.Render("filter /") + h.filter.View() + "\n")
	}
	if h.msg != "" {
		b.WriteString("\n  " + t.Warn.Render(clip(h.msg, max(10, f.Width-4))) + "\n")
	}
	hint := "enter launch · i note · s summarize · p preview · / filter · esc cancel"
	switch {
	case h.noting:
		hint = "enter keep the note · esc done"
	case h.finding:
		hint = "type to filter · enter keep · esc clear"
	case h.summarizing:
		hint = "esc stop the summary"
	}
	b.WriteString("\n  " + t.Dim.Render(clip(hint, max(10, f.Width-4))))
	return b.String()
}

// fitNote sizes the note to the pane's width, so a long one scrolls inside it.
func (h *handoffState) fitNote(width int) {
	if h == nil {
		return
	}
	pane := max(20, width-4)
	if width >= 100 {
		pane = width - handoffListWidth - 3
	}
	setInputWidth(&h.note, max(10, pane-9))
}

// resizeFull fits the full-text pager to the terminal and re-wraps its text.
func (h *handoffState) resizeFull(width, height int) {
	if h == nil || h.full == nil || h.preview == nil {
		return
	}
	w := max(20, width-4)
	// The heading and the blank under it sit above the pager, inside the body.
	h.full.Width, h.full.Height = w, max(1, height-chromeHeight-2)
	h.full.SetContent(lipgloss.NewStyle().Width(w).Render(adapter.StripControls(h.preview.Text)))
}

// listRows is the line budget for the target list: the frame minus the header,
// hint, filter and message lines and whatever sits under the list.
func (h *handoffState) listRows(f Frame, below int) int {
	used := 5 + below // header and blank, trailing newline, blank and hint
	if h.finding || h.filter.Value() != "" {
		used += 2
	}
	if h.msg != "" {
		used += 2
	}
	return max(3, f.Height-used)
}

func (h *handoffState) listView(t *Theme, width, rows int) string {
	var lines []string
	selLine := 0
	group := ""
	for i, tg := range h.targets {
		if tg.cli != group {
			group = tg.cli
			lines = append(lines, "  "+t.CLI(tg.cli).Render(clip(tg.cli, width-2)))
		}
		selected := i == h.idx
		if selected {
			selLine = len(lines)
		}
		ink := t.Ink(selected)
		label := tg.label
		if tg.cli == h.sess.CLI && tg.id == tg.cli {
			label = tg.cli + " (this CLI)"
		}
		suffix := ""
		if why := h.unusable(tg); why != "" {
			suffix = " — " + why
		} else if m := h.mode(tg); m != handoff.ModeNative {
			suffix = " · " + string(m)
		}
		content := "  " + label + ink.Dim().Render(suffix)
		if h.unusable(tg) != "" && !selected {
			content = ink.Faint().Render("  " + label + suffix)
		}
		lines = append(lines, row(t, selected, width, clip(content, max(4, width-2))))
	}
	if len(h.targets) == 0 {
		lines = append(lines, t.Dim.Render("  no targets"))
	}
	if rows > 0 {
		start, end := listWindow(selLine, len(lines), rows)
		lines = lines[start:end]
	}
	return strings.Join(lines, "\n")
}

func (h *handoffState) paneView(t *Theme, spin string, width int) string {
	line := func(label, value string) string {
		return t.Dim.Render(pad(label, 8)) + clip(value, max(4, width-8))
	}
	var rows []string
	tg, ok := h.current()
	switch {
	case !ok:
		return t.Dim.Render("no target selected")
	case h.unusable(tg) != "":
		return t.Warn.Render(lipgloss.NewStyle().Width(width).Render(tg.label + " is not usable: " + h.unusable(tg)))
	case !h.loaded:
		return spin + t.Dim.Render(" reading the conversation…")
	case h.loadErr != nil:
		return t.Err.Render(clip("cannot read the conversation: "+h.loadErr.Error(), width))
	case h.previewErr != nil && h.previewFor == tg.id:
		return t.Err.Render(clip(h.previewErr.Error(), width))
	case h.preview == nil || h.previewFor != tg.id:
		return spin + t.Dim.Render(" working out the handoff…")
	}
	p := h.preview
	rows = append(rows, line("mode", h.modeLine(tg, p)))
	if p.Dir != "" {
		rows = append(rows, line("folder", onOneLine(p.Dir)), line("", "the session's own folder is gone"))
	}
	if p.Delivery.Mode == handoff.ModeFork {
		rows = append(rows, line("keeps", fmt.Sprintf("all %d turns, tool calls included", p.Total)))
	} else {
		keeps := fmt.Sprintf("%d/%d turns verbatim", p.Turns, p.Total)
		rows = append(rows, line("keeps", keeps))
		if p.Omitted > 0 {
			how := "your requests listed"
			if h.summary != "" {
				how = "summarized by " + h.summaryBy
			}
			rows = append(rows, line("", fmt.Sprintf("%d earlier: %s", p.Omitted, how)))
		}
		rows = append(rows, line("", fmt.Sprintf("%d files · %d tool outputs", p.Files, p.Outputs)))
		rows = append(rows, line("size", fmt.Sprintf("~%s tokens", compactCount(p.Tokens))))
	}
	if p.Last != "" {
		rows = append(rows, line("last", fmt.Sprintf("“%s”", strings.Join(strings.Fields(adapter.StripControls(p.Last)), " "))))
	}
	if h.summarizing {
		rows = append(rows, line("summary", spin+" writing with "+tg.label+"…"))
	}
	note := h.note.View()
	if !h.noting && h.note.Value() == "" {
		note = t.Faint.Render("— waits for you (i to add a first message)")
	}
	rows = append(rows, "", line("note", note))
	return strings.Join(rows, "\n")
}

func (h *handoffState) modeLine(tg newChatTarget, p *handoff.Preview) string {
	switch p.Delivery.Mode {
	case handoff.ModeFork:
		return "fork — " + tg.cli + "'s own fork of this session"
	case handoff.ModePrompt:
		if tg.cli == "antigravity" {
			return "text seed — Antigravity internal state is not copied"
		}
		if p.Delivery.Reason != "" {
			return "first message — " + p.Delivery.Reason
		}
		return "first message"
	}
	a, _ := adapter.ByID(tg.cli)
	sd, _ := a.(adapter.Seeder)
	v := adapter.VersionToken(h.installed[tg.cli].Version)
	switch {
	case sd == nil || v == "":
		return "native session"
	case adapter.CompareVersions(v, sd.SeedVerifiedThrough()) <= 0:
		return fmt.Sprintf("native session (%s %s ✓)", tg.cli, v)
	default:
		return fmt.Sprintf("native session (%s %s, newer than verified — checked at launch)", tg.cli, v)
	}
}

// compactCount writes 21400 as "21k".
func compactCount(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

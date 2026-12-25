// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/delegate"
	"github.com/maxpill/swrm/internal/loop"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/session"
)

type (
	// loopTarget is one row of the form: a CLI and a profile. off marks one that
	// cannot take a round.
	loopTarget struct {
		cli, profile, label, note string
		off                       bool
	}
	// loopProject is a folder a loop can work in. splits says its agents can get
	// a worktree each.
	loopProject struct {
		dir, warning string
		splits       bool
	}
	// loopOffer is what a form is made from. of is the loop it changes, nil for a
	// new one, and resume starts that again.
	loopOffer struct {
		targets  []loopTarget
		projects []loopProject
		risks    []loop.Warning
		awake    bool // whether this computer can be kept awake
		of       *loop.View
		resume   bool
	}
	loopFormMsg struct {
		loopOffer
		err error
	}
)

const (
	loopPromptRows = 8
	// loopProjects bounds the folders to choose from.
	loopProjects = 12

	loopYes        = "yes"
	loopNo         = "no"
	loopAuto       = "auto"
	loopOwnTrees   = "a worktree each"
	loopThisFolder = "this folder"
	loopNewChat    = "a new conversation"
	loopSameChat   = "the same conversation"
)

// loadForm gathers what the form offers, from the caches.
func (s *loopScreen) loadForm(of *loop.View, resume bool) tea.Cmd {
	reg, workDir := s.registry, s.workDir
	dirs := make([]string, len(s.loops))
	for i, v := range s.loops {
		dirs[i] = v.Dir
	}
	return s.run("looking for installed CLIs…", func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
		defer cancel()
		msg := loopFormMsg{loopOffer: loopOffer{of: of, resume: resume, awake: loop.CanKeepAwake()}}
		clis, err := account.Inventory(ctx, reg.All(), workDir)
		if err != nil {
			msg.err = err
			return msg
		}
		msg.targets = loopTargets(reg, clis, time.Now())
		var ids []string
		for _, t := range msg.targets {
			if !slices.Contains(ids, t.cli) {
				ids = append(ids, t.cli)
			}
		}
		msg.risks = loop.Preflight(ctx, ids)
		if of == nil {
			msg.projects = loopFolders(ctx, workDir, dirs)
		}
		return msg
	})
}

func loopTargets(reg adapter.Registry, clis []account.CLIStatus, now time.Time) []loopTarget {
	var out []loopTarget
	for _, c := range clis {
		a, ok := reg.ByID(c.ID)
		if !ok || !c.Detection.Installed || delegate.CanTake(a, adapter.Full) != nil {
			continue
		}
		for _, p := range c.Profiles {
			t := loopTarget{cli: c.ID, profile: p.Name, label: p.Target(), note: limitCell(&p, now, 60)}
			if p.IsStandard {
				t.label = c.ID
			}
			if p.Login.SignedOut() {
				t.note, t.off = "signed out", true
			}
			out = append(out, t)
		}
	}
	return out
}

// loopFolders is where a loop can start: here, then the projects of the latest
// conversations and of earlier loops. A folder that holds the home folder comes
// last, and only when swrm was started in it.
func loopFolders(ctx context.Context, workDir string, dirs []string) []loopProject {
	cache, _ := session.Load(config.SessionCachePath())
	var out []loopProject
	add := func(dir string, always bool) {
		st, err := os.Stat(dir)
		if dir == "" || err != nil || !st.IsDir() || race.IDIn(race.Dir(), dir) != "" && dir != workDir ||
			slices.ContainsFunc(out, func(p loopProject) bool { return config.PathKey(p.dir) == config.PathKey(dir) }) {
			return
		}
		if p := (loopProject{dir: dir, warning: loop.DirWarning(dir)}); p.warning == "" || always {
			out = append(out, p)
		}
	}
	if loop.DirWarning(workDir) == "" {
		add(workDir, false)
	}
	for _, s := range cache.Sessions {
		if len(out) == loopProjects {
			break
		}
		add(s.Cwd, false)
	}
	for _, dir := range dirs {
		add(dir, false)
	}
	add(workDir, true)
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() { out[i].splits = loop.CanSplit(ctx, out[i].dir) })
	}
	wg.Wait()
	return out
}

// loopForm starts a loop, or changes or resumes the one called of.
type loopForm struct {
	*form
	loopOffer
	now  func() time.Time
	home string
	// past are the earlier loops, the newest first: ↑ in the prompt brings back
	// one after another, then the text typed before the first.
	past   []loop.View
	pastAt int
	typed  string
	// ends is the end the form opened on, as text.
	ends string
}

func (s *loopScreen) openForm(msg loopOffer) {
	t := s.t
	f := &loopForm{loopOffer: msg, now: s.now, home: s.home}
	prompt := s.draft
	if msg.of != nil {
		prompt = msg.of.Prompt
	} else {
		f.past = slices.SortedFunc(slices.Values(s.loops), func(a, b loop.View) int { return b.Started.Compare(a.Started) })
	}
	fields := []formField{areaField(t, "prompt", "what every agent does in every round", prompt, loopPromptRows)}
	if len(msg.projects) > 0 {
		dirs := make([]string, len(msg.projects))
		for i, p := range msg.projects {
			dirs[i] = tildePath(p.dir, s.home)
		}
		where := choiceField("where", dirs, 0)
		where.compact, where.help = true, "space cycles"
		fields = append(fields, where)
	}
	for i, tg := range msg.targets {
		fld := countField(tg.label, tg.note, 0, loop.MaxAgents)
		if tg.off {
			fld = formField{label: tg.label, note: tg.note, static: true}
		}
		if i == 0 {
			fld.head = "who"
		}
		fields = append(fields, fld)
	}
	until := textField(t, "until", "07:00", "", false, func(text string) error {
		_, err := loop.ParseUntil(text, time.Now())
		return err
	})
	until.head, until.help, until.room = "how", "07:00 or 8h; empty: until you stop it", 8
	hidden := []formField{
		choiceField("each round", []string{loopNewChat, loopSameChat}, 0),
		choiceField("end when done", []string{loopNo, loopYes}, 0),
	}
	if msg.of == nil {
		place := choiceField("work in", []string{loopAuto, loopOwnTrees, loopThisFolder}, 0)
		place.help = "auto: a worktree each from 2 agents in a git repository"
		hidden = append([]formField{place}, hidden...)
	}
	if msg.awake {
		awake := choiceField("keep awake", []string{loopYes, loopNo}, 0)
		awake.help = "the lid has to stay open"
		hidden = append(hidden, awake)
	}
	fields = append(append(fields, until, foldField("more", len(hidden))), hidden...)
	switch {
	case msg.of == nil:
		f.form = newForm(t, "new loop", fields...)
		f.submit = "start"
		if len(f.past) > 0 {
			f.hint = "↑ brings back an earlier one"
			f.takeFrom(f.past[0])
		}
	case msg.resume:
		f.form = newForm(t, "resume "+msg.of.ID, fields...)
		f.submit = "resume"
		f.takeFrom(*msg.of)
	default:
		f.form = newForm(t, "change "+msg.of.ID, fields...)
		f.submit = "save"
		f.takeFrom(*msg.of)
	}
	f.ends = f.Value(f.at("until"))
	f.onChange = func(*form) { f.refresh() }
	f.refresh()
	f.setWidth(s.width)
	s.form = f
}

func (f *loopForm) keys() []key.Binding {
	enter := "next/" + f.submit
	if f.fields[f.focus].area != nil {
		enter = "new line"
	}
	return []key.Binding{
		key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", f.submit)),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", enter)),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	}
}

// at is the place of a field, -1 when this form has none of that name.
func (f *loopForm) at(label string) int {
	return slices.IndexFunc(f.fields, func(fld formField) bool { return fld.label == label })
}

func (f *loopForm) choose(label, choice string) {
	if i := f.at(label); i >= 0 {
		f.fields[i].choice = max(0, slices.Index(f.fields[i].choices, choice))
	}
}

// takeFrom sets the agents and the options of a loop. In a form that changes
// that loop its agents are the least there can be.
func (f *loopForm) takeFrom(v loop.View) {
	for _, tg := range f.targets {
		fld := &f.fields[f.at(tg.label)]
		if fld.static {
			continue
		}
		fld.n = 0
		for _, a := range v.Agents {
			if a.CLI == tg.cli && a.Profile == tg.profile {
				fld.n++
			}
		}
		if f.of != nil {
			fld.least = fld.n
		}
	}
	until := &f.fields[f.at("until")]
	until.input.SetValue("")
	if !v.Until.IsZero() {
		until.input.SetValue(v.Until.In(f.now().Location()).Format("15:04"))
	}
	until.stored, until.opened = until.input.Value(), until.input.Value()
	place := loopAuto
	switch at := slices.IndexFunc(f.projects, func(p loopProject) bool { return p.dir == v.Dir }); {
	case v.Race != "" && len(v.Agents) == 1:
		place = loopOwnTrees
	case v.Race == "" && len(v.Agents) > 1 && at >= 0 && f.projects[at].splits:
		place = loopThisFolder
	}
	f.choose("work in", place)
	f.choose("each round", pick(v.SameChat, loopSameChat, loopNewChat))
	f.choose("end when done", pick(v.UntilDone, loopYes, loopNo))
	f.choose("keep awake", pick(v.Awake, loopYes, loopNo))
}

func pick(first bool, a, b string) string {
	if first {
		return a
	}
	return b
}

// recall brings back the next earlier loop, or what was typed before the first.
func (f *loopForm) recall() {
	if f.pastAt == 0 {
		f.typed = f.fields[0].area.Value()
	}
	f.pastAt = (f.pastAt + 1) % (len(f.past) + 1)
	prompt := f.typed
	if f.pastAt > 0 {
		v := f.past[f.pastAt-1]
		prompt = v.Prompt
		f.takeFrom(v)
		if i := slices.IndexFunc(f.projects, func(p loopProject) bool { return p.dir == v.Dir }); i >= 0 {
			f.fields[f.at("where")].choice = i
		}
	}
	area := f.fields[0].area
	area.SetValue(prompt)
	// The next ↑ goes on through the loops, ↓ into the text.
	for area.Line() > 0 || area.LineInfo().RowOffset > 0 {
		area.CursorUp()
	}
	area.CursorStart()
	f.fields[0].growArea()
	f.err = ""
	f.refresh()
}

// project is the folder the loop will work in.
func (f *loopForm) project() loopProject {
	if i := f.at("where"); i >= 0 {
		return f.projects[f.fields[i].choice]
	}
	return loopProject{}
}

// wants are the agents to start: in a form that changes a loop only the new ones.
func (f *loopForm) wants() (out []loop.Want) {
	for _, tg := range f.targets {
		if fld := f.fields[f.at(tg.label)]; fld.n > fld.least {
			out = append(out, loop.Want{CLI: tg.cli, Profile: tg.profile, Count: fld.n - fld.least, Loose: true})
		}
	}
	return out
}

func countWants(wants []loop.Want) int {
	n := 0
	for _, w := range wants {
		n += w.Count
	}
	return n
}

// until is the end the form asks for, zero for none. An end nobody touched
// stays exactly what it was while it is still to come.
func (f *loopForm) until() (time.Time, error) {
	text := f.Value(f.at("until"))
	switch {
	case text == "":
		return time.Time{}, nil
	case f.of != nil && text == f.ends && f.of.Until.After(f.now()):
		return f.of.Until, nil
	}
	return loop.ParseUntil(text, f.now())
}

// refresh says beside and under the fields what they come to.
func (f *loopForm) refresh() {
	now := f.now()
	if i := f.at("where"); i >= 0 && len(f.projects) > 1 {
		f.fields[i].note = fmt.Sprintf("%d of %d projects", f.fields[i].choice+1, len(f.projects))
	}
	end, err := f.until()
	until := &f.fields[f.at("until")]
	switch {
	case err != nil:
		until.note = ""
	case end.IsZero():
		until.note = "until you stop it"
	default:
		until.note = "in " + minutes(end.Sub(now))
	}
	vals := f.named()
	how := []string{pick(vals["each round"] == loopSameChat, "one conversation", "a new chat every round")}
	trees := f.trees()
	if f.of == nil {
		how = append([]string{pick(trees, loopOwnTrees, "in the folder itself")}, how...)
	}
	if vals["end when done"] == loopYes {
		how = append(how, "ends when done")
	}
	if f.awake {
		how = append(how, pick(vals["keep awake"] == loopYes, "keeps the Mac awake", "the Mac may sleep"))
	}
	f.fields[f.at("more")].says = strings.Join(how, " · ")
	f.preview, f.warns = f.summary(end), f.warnings(trees)
}

// trees reports whether the agents of a new loop get a worktree each.
func (f *loopForm) trees() bool {
	switch f.named()["work in"] {
	case loopOwnTrees:
		return true
	case loopAuto:
		return countWants(f.wants()) > 1 && f.project().splits
	}
	return false
}

// summary is what submitting does, in a sentence or two.
func (f *loopForm) summary(end time.Time) string {
	wants := f.wants()
	who := make([]string, len(wants))
	for i, w := range wants {
		at := slices.IndexFunc(f.targets, func(t loopTarget) bool { return t.cli == w.CLI && t.profile == w.Profile })
		if who[i] = f.targets[at].label; w.Count > 1 {
			who[i] = strconv.Itoa(w.Count) + " " + who[i]
		}
	}
	names, ends := strings.Join(who, ", "), "until you stop it"
	if !end.IsZero() {
		ends = "until " + end.Format("Mon 15:04")
	}
	if f.of == nil {
		if len(wants) == 0 {
			return "nobody works yet: give an agent a number"
		}
		return fmt.Sprintf("%s: %s, %s, %s. Everything they ask to do is approved.", plural(countWants(wants), "agent"), names,
			pick(f.trees(), loopOwnTrees, "in "+tildePath(f.project().dir, f.home)), ends)
	}
	var says []string
	if f.resume {
		says = append(says, fmt.Sprintf("%s on %s", pick(len(f.of.Agents) == 1, "the agent goes", "the agents go"), ends))
	} else if !end.Equal(f.of.Until) {
		says = append(says, "it runs "+ends)
	}
	if f.Value(0) != strings.TrimSpace(f.of.Prompt) {
		says = append(says, "the next rounds get the new prompt")
	}
	if len(wants) > 0 {
		says = append(says, names+" "+pick(countWants(wants) == 1, "joins", "join"))
	}
	if f.optionsChanged() {
		says = append(says, "the options change")
	}
	if len(says) == 0 {
		return "nothing is changed yet"
	}
	return strings.Join(says, ", ")
}

func (f *loopForm) optionsChanged() bool {
	l := f.of.Loop
	f.set(&l, l.Until)
	return l.SameChat != f.of.SameChat || l.UntilDone != f.of.UntilDone || l.Awake != f.of.Awake
}

// set puts what the form says into a loop.
func (f *loopForm) set(l *loop.Loop, end time.Time) {
	vals := f.named()
	l.Prompt, l.Until = vals["prompt"], end
	l.SameChat, l.UntilDone = vals["each round"] == loopSameChat, vals["end when done"] == loopYes
	if f.awake {
		l.Awake = vals["keep awake"] == loopYes
	}
}

// warnings are what may spoil this loop.
func (f *loopForm) warnings(trees bool) []string {
	wants := f.wants()
	works := func(cli string) bool {
		return slices.ContainsFunc(wants, func(w loop.Want) bool { return w.CLI == cli }) ||
			f.resume && slices.ContainsFunc(f.of.Agents, func(a loop.Agent) bool { return a.CLI == cli })
	}
	var out []string
	if len(wants) == 0 && !f.resume {
		return nil
	}
	if f.of == nil {
		p := f.project()
		if p.warning != "" {
			out = append(out, p.warning)
		}
		switch {
		case trees && !p.splits:
			out = append(out, "worktrees need a git repository with a commit; "+tildePath(p.dir, f.home)+" is none")
		case !trees && countWants(wants) > 1:
			out = append(out, "the agents share one folder and may get in each other's way")
		}
	}
	for _, w := range f.risks {
		if w.CLI == "" || works(w.CLI) {
			out = append(out, w.Text)
		}
	}
	return out
}

func (s *loopScreen) updateForm(msg tea.KeyMsg) tea.Cmd {
	f := s.form
	if len(f.past) > 0 && f.focus == 0 && msg.String() == "up" && !takesKey(f.fields[0].area, "up") {
		f.recall()
		return nil
	}
	submitted, cancelled, cmd := f.Update(msg)
	switch {
	case cancelled:
		if f.of == nil {
			s.draft = f.Value(0)
		}
		s.form = nil
	case submitted:
		return s.submit(f)
	}
	return cmd
}

// submit starts, resumes or changes a loop. The form comes back when that fails.
func (s *loopScreen) submit(f *loopForm) tea.Cmd {
	end, err := f.until()
	if err != nil {
		f.err = err.Error()
		return nil
	}
	wants := f.wants()
	if f.of == nil && len(wants) == 0 {
		f.err = "give at least one agent a number"
		if len(f.targets) == 0 {
			f.err = "no installed CLI can run a loop; the clis tab in manage installs one"
		}
		return nil
	}
	s.sent, s.form = f, nil
	if f.of != nil {
		return s.submitChange(f, wants, end)
	}
	var l loop.Loop
	f.set(&l, end)
	o := loop.Options{
		Prompt: l.Prompt, Dir: f.project().dir, Agents: wants, Until: end,
		SameChat: l.SameChat, UntilDone: l.UntilDone, Awake: l.Awake,
	}
	switch f.named()["work in"] {
	case loopOwnTrees:
		o.Place = loop.Worktrees
	case loopThisFolder:
		o.Place = loop.Here
	}
	return s.run("starting the agents…", s.bg.settled(s.tracked(func(ctx context.Context) loopDoneMsg {
		var notes []string
		l, err := startLoop(ctx, o, func(n string) { notes = append(notes, onOneLine(n)) })
		note := l.ID + " runs in the background, also after you close swrm"
		return loopDoneMsg{id: l.ID, note: strings.Join(append([]string{note}, notes...), " · "), err: err}
	})))
}

func (s *loopScreen) submitChange(f *loopForm, wants []loop.Want, end time.Time) tea.Cmd {
	id, resume, picked := f.of.ID, f.resume, s.selectedAgent(*f.of).Name
	busy := "changing " + id + "…"
	if resume {
		busy = "starting " + id + "…"
	}
	to := f.of.Loop
	f.set(&to, end)
	set := func(l *loop.Loop) {
		l.Prompt, l.Until, l.SameChat, l.UntilDone, l.Awake = to.Prompt, to.Until, to.SameChat, to.UntilDone, to.Awake
	}
	return s.run(busy, s.bg.settled(s.tracked(func(ctx context.Context) loopDoneMsg {
		out := loopDoneMsg{id: id}
		v, err := changeLoop(ctx, id, set, wants)
		switch {
		case err != nil:
			out.err = err
		case resume:
			_, out.err = resumeLoop(ctx, id, end, picked)
			out.note = id + " runs in the background, also after you close swrm"
		case v.Running:
			out.note = id + " changed; a new prompt counts from the next round"
		default:
			out.note = id + " changed; r starts it again"
		}
		return out
	})))
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"strconv"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/delegate"
	"github.com/maxpill/swrm/internal/loop"
)

// loopTarget is one row of the form: a CLI and a profile that can take rounds.
// A blank profile is the one a direct launch here picks, failover included.
type loopTarget struct{ cli, profile, label, note string }

type (
	loopFormMsg struct {
		targets []loopTarget
		awake   bool // whether this computer can be kept awake
		err     error
	}
	// loopCheckedMsg is what the user should read before the loop starts.
	loopCheckedMsg struct {
		opts     loop.Options
		warnings []string
	}
)

const (
	loopPromptRows = 8
	loopYes        = "yes"
	loopNo         = "no"
	loopOwnTrees   = "a worktree each"
	loopThisFolder = "this folder"
	loopSameChat   = "the same conversation"
)

// loopFormCmd lists the profiles a loop can run, from the caches.
func loopFormCmd(reg adapter.Registry, dir string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
		defer cancel()
		clis, err := account.Inventory(ctx, reg.All(), dir)
		if err != nil {
			return loopFormMsg{err: err}
		}
		return loopFormMsg{targets: loopTargets(reg, clis, time.Now()), awake: loop.CanKeepAwake()}
	}
}

func loopTargets(reg adapter.Registry, clis []account.CLIStatus, now time.Time) []loopTarget {
	var out []loopTarget
	for _, c := range clis {
		a, ok := reg.ByID(c.ID)
		if !ok || !c.Detection.Installed || delegate.CanTake(a, adapter.Full) != nil {
			continue
		}
		direct := launchedHere(c.Profiles)
		for _, p := range c.Profiles {
			t := loopTarget{cli: c.ID, profile: p.Name, label: p.Target(), note: limitCell(&p, now, 60)}
			if p.IsStandard {
				t.label = c.ID
			}
			if p.Name == direct {
				t.profile = ""
			}
			if p.Login.SignedOut() {
				t.note = "signed out"
			}
			out = append(out, t)
		}
	}
	return out
}

// launchedHere is the profile a direct launch in this folder starts as.
func launchedHere(profiles []account.Status) string {
	name := ""
	for _, p := range profiles {
		if p.Here {
			return p.Name
		}
		if p.Default {
			name = p.Name
		}
	}
	return name
}

// loopForm is the form of a new loop and the rows its counts stand for.
type loopForm struct {
	*form
	targets []loopTarget
}

func newLoopForm(t *Theme, msg loopFormMsg, dir, prompt string) *loopForm {
	fields := []formField{areaField(t, "prompt", "what every agent does in every round", prompt, loopPromptRows)}
	for i, tg := range msg.targets {
		f := countField(tg.label, tg.note, 0, loop.MaxAgents)
		if i == 0 {
			f.head = "how many agents"
		}
		fields = append(fields, f)
	}
	until := textField(t, "until", "07:00 or 8h; empty: until you stop it", "", false, func(s string) error {
		_, err := loop.ParseUntil(s, time.Now())
		return err
	})
	until.head = "how"
	place := choiceField("work in", []string{"auto", loopOwnTrees, loopThisFolder}, 0)
	place.help = "auto: a worktree each from 2 agents in a git repository"
	fields = append(fields, until, place,
		choiceField("each round", []string{"a new conversation", loopSameChat}, 0),
		choiceField("end when done", []string{loopNo, loopYes}, 0))
	if msg.awake {
		awake := choiceField("keep awake", []string{loopYes, loopNo}, 0)
		awake.help = "the lid has to stay open"
		fields = append(fields, awake)
	}
	return &loopForm{form: newForm(t, "new loop in "+dir, fields...), targets: msg.targets}
}

func (f *loopForm) keys() []key.Binding {
	enter := "next/start"
	if f.fields[f.focus].area != nil {
		enter = "new line"
	}
	return []key.Binding{
		key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "start")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", enter)),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	}
}

// options is what the form asks for; it has been validated.
func (f *loopForm) options(dir string, now time.Time) loop.Options {
	vals := f.named()
	o := loop.Options{
		Prompt: vals["prompt"], Dir: dir,
		SameChat: vals["each round"] == loopSameChat, UntilDone: vals["end when done"] == loopYes, Awake: vals["keep awake"] == loopYes,
	}
	o.Until, _ = loop.ParseUntil(vals["until"], now)
	switch vals["work in"] {
	case loopOwnTrees:
		o.Place = loop.Worktrees
	case loopThisFolder:
		o.Place = loop.Here
	}
	for i, t := range f.targets {
		if n, _ := strconv.Atoi(f.Value(i + 1)); n > 0 {
			o.Agents = append(o.Agents, loop.Want{CLI: t.cli, Profile: t.profile, Count: n})
		}
	}
	return o
}

func (s *loopScreen) updateForm(msg tea.KeyMsg) tea.Cmd {
	submitted, cancelled, cmd := s.form.Update(msg)
	switch {
	case cancelled:
		s.draft, s.form = s.form.Value(0), nil
	case submitted:
		opts := s.form.options(s.workDir, s.now())
		if len(opts.Agents) == 0 {
			s.form.err = "give at least one CLI an agent"
			if len(s.form.targets) == 0 {
				s.form.err = "no installed CLI can run a loop; the clis tab in manage installs one"
			}
			return nil
		}
		s.sent, s.form = s.form, nil
		return s.run("checking…", func() tea.Msg {
			clis := make([]string, len(opts.Agents))
			for i, w := range opts.Agents {
				clis[i] = w.CLI
			}
			return loopCheckedMsg{opts: opts, warnings: loopPreflight(context.Background(), opts.Dir, clis)}
		})
	}
	return cmd
}

// applyCheck starts the loop, after a question when something may spoil the night.
func (s *loopScreen) applyCheck(msg loopCheckedMsg) tea.Cmd {
	start := func() tea.Cmd {
		return s.run("starting the agents…", s.launch(func(ctx context.Context) loopStartedMsg {
			var out loopStartedMsg
			out.loop, out.err = startLoop(ctx, msg.opts, func(n string) { out.notes = append(out.notes, n) })
			return out
		}))
	}
	s.busy = ""
	if len(msg.warnings) == 0 {
		return start()
	}
	s.ask = yesNo("start anyway?", start, msg.warnings...)
	return nil
}

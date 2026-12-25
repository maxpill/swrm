// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/syncer"
	"github.com/maxpill/swrm/internal/variant"
)

// profileForm is a form about one profile, or with add about a CLI's new one.
type profileForm struct {
	*form
	do  string // add, edit, rename, copy or failover
	v   variant.Variant
	seq int // the submit this is the answer to
}

// cliChangedMsg reports a change to variants.toml made from the clis screen.
type cliChangedMsg struct {
	note   string
	target string // the profile to select afterwards
	err    error
	seq    int // the form submit this answers; 0 for a change no form made
	// created is a new profile or copy with a home of its own: its config is
	// synced and a login offered.
	created *variant.Variant
	// synced is an edited one, which only needs the sync.
	synced *variant.Variant
}

// homeSyncedMsg follows a profile's home getting its config; done is nil when
// there was nothing to sync.
type homeSyncedMsg struct {
	v     variant.Variant
	offer bool // offer to sign in
	done  *syncDoneMsg
}

// askKind settles what a new profile is, because the two need different fields.
func (s *clisScreen) askKind(cli string) {
	open := func(provider bool) func() tea.Cmd {
		return func() tea.Cmd { return s.openAddForm(cli, provider) }
	}
	account := "a second login of yours, in a home of its own"
	if variant.DefaultHome(cli, "x") == "" {
		account = "a second login of yours, started with a stored token"
	}
	s.ask = &question{title: "new " + cli + " profile", answers: []answer{
		{key: "a", label: "account", about: account, do: open(false)},
		{key: "p", label: "provider", about: "another API behind " + cli + ", set by its env", do: open(true)},
	}}
}

func (s *clisScreen) openForm(pf *profileForm) tea.Cmd {
	s.form = pf
	pf.setWidth(s.width)
	return textinput.Blink
}

func (s *clisScreen) openAddForm(cli string, provider bool) tea.Cmd {
	name := textField(s.t, "name", "work", "", true, variant.ValidateName)
	desc := textField(s.t, "description", "optional", "", false, nil)
	v := variant.Variant{CLI: cli}
	if provider {
		return s.openForm(&profileForm{do: "add", v: v, form: newForm(s.t, "new "+cli+" provider", name,
			textField(s.t, "env", "ANTHROPIC_BASE_URL=https://…, ANTHROPIC_AUTH_TOKEN=$MY_KEY", "", true, validateProfileEnv), desc)})
	}
	fields := []formField{name, desc}
	if home := variant.DefaultHome(cli, "<name>"); home != "" {
		fields = append(fields, textField(s.t, "home", tildePath(home, s.home), "", false, nil))
	}
	return s.openForm(&profileForm{do: "add", v: v, form: newForm(s.t, "new "+cli+" account", fields...)})
}

// updateProfileKey handles the keys that change the selected profile itself.
func (s *clisScreen) updateProfileKey(msg tea.KeyMsg, p *account.Status) tea.Cmd {
	v := p.Variant
	switch {
	case key.Matches(msg, s.keyCopy):
		suggested := v.Name + "-copy"
		if v.IsStandard {
			suggested = ""
		}
		return s.openForm(&profileForm{do: "copy", v: v, form: newForm(s.t, "copy of "+v.Target(),
			textField(s.t, "name", "work", suggested, true, variant.ValidateName),
			textField(s.t, "description", "optional", v.Description, false, nil),
			textField(s.t, "env", "KEY=VALUE, KEY=$VAR", strings.Join(v.Env, ", "), false, validateProfileEnv))})
	case key.Matches(msg, s.keyFailover) && !account.ReportsPlan(v.CLI):
		s.note = v.CLI + " does not say when a plan is used up, so there is nothing to fail over on"
		return nil
	case !key.Matches(msg, s.keyEdit, s.keyRename, s.keyRemove, s.keyFailover):
		return nil
	case v.IsStandard:
		s.note = "standard is " + v.CLI + "'s own login; n adds a profile that can be changed"
		return nil
	case key.Matches(msg, s.keyEdit):
		return s.openForm(&profileForm{do: "edit", v: v, form: newForm(s.t, "edit "+v.Target(),
			textField(s.t, "description", "optional", v.Description, false, nil),
			textField(s.t, "env", "KEY=VALUE, KEY=$VAR", strings.Join(v.Env, ", "), false, validateProfileEnv),
			textField(s.t, "home", "none", v.Home, false, nil))})
	case key.Matches(msg, s.keyRename):
		return s.openForm(&profileForm{do: "rename", v: v, form: newForm(s.t, "rename "+v.Target(),
			textField(s.t, "name", v.Name, v.Name, true, variant.ValidateName))})
	case key.Matches(msg, s.keyFailover):
		return s.openFailoverForm(p)
	}
	lines := []string{"its folders and failover entries go with it"}
	if v.Home != "" {
		lines = append(lines, "its sessions and login stay in "+tildePath(v.Home, s.home))
	}
	s.ask = yesNo("remove "+v.Target()+"?", func() tea.Cmd {
		return s.run("removing "+v.Target()+"…", func() tea.Msg { return removeProfile(v) })
	}, lines...)
	return nil
}

func (s *clisScreen) openFailoverForm(p *account.Status) tea.Cmd {
	var others []string
	for _, c := range s.list.clis {
		for _, o := range c.Profiles {
			if o.CLI == p.CLI && o.Name != p.Name && !o.IsStandard {
				others = append(others, o.Name)
			}
		}
	}
	if len(others) == 0 {
		s.note = p.CLI + " has no other profile to fall back to; n adds one"
		return nil
	}
	f := newForm(s.t, "when "+p.Target()+" runs out of plan",
		textField(s.t, "start as", strings.Join(others, ", "), strings.Join(p.Failover, ", "), false, func(v string) error {
			for _, n := range splitNames(v) {
				if !slices.Contains(others, n) {
					return fmt.Errorf("no profile %q — there is %s", n, strings.Join(others, ", "))
				}
			}
			return nil
		}))
	f.preview = s.t.Faint.Render("in this order, separated by commas; empty or none turns it off")
	return s.openForm(&profileForm{do: "failover", v: p.Variant, form: f})
}

// splitNames reads a failover list; none alone means off, as on the command line.
func splitNames(v string) []string {
	names := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	if len(names) == 1 && names[0] == "none" {
		return nil
	}
	return names
}

func validateProfileEnv(v string) error {
	_, err := variant.ParseEnvList(v)
	return err
}

func (s *clisScreen) updateForm(msg tea.KeyMsg) tea.Cmd {
	submitted, cancelled, cmd := s.form.Update(msg)
	switch {
	case cancelled:
		s.form = nil
	case submitted:
		s.submits++
		pf := s.form
		pf.seq = s.submits
		s.form, s.inFlight = nil, pf
		do, v, seq, vals := pf.do, pf.v, pf.seq, pf.named()
		return s.run("saving…", func() tea.Msg {
			msg := saveProfile(do, v, vals)
			msg.seq = seq
			return msg
		})
	}
	return cmd
}

// saveProfile does what a submitted form says.
func saveProfile(do string, v variant.Variant, vals map[string]string) cliChangedMsg {
	vs, err := variant.Load()
	if err != nil {
		return cliChangedMsg{err: err}
	}
	name := vals["name"]
	switch do {
	case "rename":
		if err := vs.Rename(v.CLI, v.Name, name); err != nil {
			return cliChangedMsg{err: err}
		}
		return cliChangedMsg{note: "renamed " + v.Target() + " to @" + name, target: v.CLI + "@" + name}
	case "failover":
		chain := splitNames(vals["start as"])
		if err := vs.SetFailover(v.CLI, v.Name, chain); err != nil {
			return cliChangedMsg{err: err}
		}
		if len(chain) == 0 {
			return cliChangedMsg{note: v.Target() + " no longer falls back to another profile", target: v.Target()}
		}
		return cliChangedMsg{note: v.Target() + " falls back to " + strings.Join(chain, " → "), target: v.Target()}
	}

	v.Description = vals["description"]
	if env, ok := vals["env"]; ok {
		if v.Env, err = variant.ParseEnvList(env); err != nil {
			return cliChangedMsg{err: err}
		}
	}
	if do == "edit" {
		v.Home = vals["home"]
		if err := vs.Edit(v.CLI, v.Name, v); err != nil {
			return cliChangedMsg{err: err}
		}
		saved, _ := vs.Find(v.CLI, v.Name)
		return cliChangedMsg{note: "saved " + v.Target(), target: v.Target(), synced: saved}
	}
	var saved *variant.Variant
	if do == "copy" {
		saved, err = vs.Copy(v.CLI, v.Name, name, v)
	} else {
		saved, err = vs.Add(variant.Variant{CLI: v.CLI, Name: name, Description: v.Description, Env: v.Env, Home: vals["home"]})
	}
	if err != nil {
		return cliChangedMsg{err: err}
	}
	out := cliChangedMsg{note: "added " + saved.Target(), target: saved.Target()}
	switch {
	case saved.Home != "":
		out.created = saved
	case saved.IsNoOp():
		out.note += "; store its token: swrm profile token " + saved.Target()
	}
	return out
}

func removeProfile(v variant.Variant) cliChangedMsg {
	vs, err := variant.Load()
	if err == nil {
		err = vs.Remove(v.CLI, v.Name)
	}
	return cliChangedMsg{note: "removed " + v.Target(), err: err}
}

// toggleBinding makes dir start as v, or stops it when it already does.
func toggleBinding(v variant.Variant, dir, shown string) cliChangedMsg {
	vs, err := variant.Load()
	if err != nil {
		return cliChangedMsg{err: err}
	}
	if vs.Bound(v.CLI, dir) == v.Name {
		if _, err := vs.Unbind(dir, v.CLI, v.Name); err != nil {
			return cliChangedMsg{err: fmt.Errorf("%w; a folder above it has one", err)}
		}
		return cliChangedMsg{note: v.CLI + " in " + shown + " starts as its default again", target: v.Target()}
	}
	if err := vs.Bind(dir, v.CLI, v.Name); err != nil {
		return cliChangedMsg{err: err}
	}
	return cliChangedMsg{note: v.CLI + " in " + shown + " now starts as @" + v.Name, target: v.Target()}
}

// applyChange shows a saved change, or brings a form that failed to save back.
func (s *clisScreen) applyChange(msg cliChangedMsg) tea.Cmd {
	s.busy = ""
	pf := s.inFlight
	if pf != nil && pf.seq == msg.seq {
		s.inFlight = nil
	}
	if msg.err != nil {
		s.err = msg.err.Error()
		if pf != nil && pf.seq == msg.seq && s.form == nil {
			pf.err, s.err = s.err, ""
			s.form = pf
			pf.setWidth(s.width)
		}
		return nil
	}
	s.note, s.next = msg.note, msg.target
	cmds := []tea.Cmd{s.load(probe{}, nil)}
	if msg.created != nil {
		cmds = append(cmds, s.syncHome(*msg.created, true))
	} else if msg.synced != nil && msg.synced.Home != "" {
		cmds = append(cmds, s.syncHome(*msg.synced, false))
	}
	return tea.Batch(cmds...)
}

// syncHome gives a profile's home the rules, servers, skills and guard hooks
// before its first launch, when the user has opted in to sync. A login waits
// for it: both write the home's .claude.json.
func (s *clisScreen) syncHome(v variant.Variant, offer bool) tea.Cmd {
	reg := s.registry
	return s.run("preparing "+v.Target()+"…", func() tea.Msg {
		out := homeSyncedMsg{v: v, offer: offer}
		if v.CLI != "claude" && v.CLI != "codex" {
			return out
		}
		if done := runSync(reg, syncer.Request{Trigger: syncer.Auto}, 0); !done.skipped {
			out.done = &done
		}
		return out
	})
}

func (s *clisScreen) homeSynced(msg homeSyncedMsg) tea.Cmd {
	s.busy = ""
	if msg.offer && !s.Capturing() {
		s.ask = yesNo("sign in to "+msg.v.Target()+" now?", func() tea.Cmd { return s.login(msg.v) },
			msg.v.CLI+" opens its own login; L does this later")
	}
	if msg.done == nil {
		return nil
	}
	if msg.done.err != nil {
		s.err = "syncing " + msg.v.Target() + ": " + msg.done.err.Error()
	}
	// Manage and the header's sync sign follow this sync like any other.
	done := *msg.done
	return func() tea.Msg { return done }
}

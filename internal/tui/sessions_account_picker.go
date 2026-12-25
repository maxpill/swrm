// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

// accountPickerState is the quick switch behind @: the clis screen's list,
// from the caches alone.
type accountPickerState struct{ list profileList }

func newAccountPickerState(clis []account.CLIStatus) *accountPickerState {
	p := &accountPickerState{}
	// There is nothing to switch in a CLI that is not here.
	p.list.set(slices.DeleteFunc(clis, func(c account.CLIStatus) bool {
		return !c.Detection.Installed && len(c.Profiles) < 2
	}))
	return p
}

// variantPickerLoadedMsg carries the profiles read off disk for the picker, so
// opening it does no I/O in Update.
type variantPickerLoadedMsg struct {
	clis []account.CLIStatus
	err  error
}

// variantSwitchedMsg reports a default switch or rotate done in a command.
// A switch from the @ picker also carries the new-chat targets re-read after
// it; one from the clis screen leaves them to newChatTargetsCmd.
type variantSwitchedMsg struct {
	note     string
	cli      string
	name     string
	picker   bool
	gen      int
	targetID string
	targets  []newChatTarget
	err      error
}

func (s *sessionsScreen) startAccountPicker() tea.Cmd {
	cwd := s.workDir
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
		defer cancel()
		clis, err := account.Inventory(ctx, adapter.All(), cwd)
		return variantPickerLoadedMsg{clis: clis, err: err}
	}
}

func (s *sessionsScreen) openAccountPicker(msg variantPickerLoadedMsg) {
	if msg.err != nil {
		s.note = "profiles: " + msg.err.Error()
		return
	}
	s.handoff = nil
	s.exportPicker = nil
	s.accountPicker = newAccountPickerState(msg.clis)
}

// pickerSwitchCmd switches (or, with rotate, advances) cli's default variant
// from the @ picker. The re-read targets supersede any load in flight.
func (s *sessionsScreen) pickerSwitchCmd(cli, name string, rotate bool) tea.Cmd {
	s.targetsReq++
	gen := s.targetsReq
	return s.bg.track(func() tea.Msg {
		msg := switchVariant(cli, name, rotate)
		msg.picker = true
		if msg.err != nil {
			return msg
		}
		msg.gen = gen
		msg.targets = loadNewChatTargets()
		msg.targetID = targetIDFor(msg.targets, cli, msg.name)
		return msg
	})
}

// switchVariant saves variants.toml and may copy antigravity credentials, so
// it only ever runs inside a command.
func switchVariant(cli, name string, rotate bool) variantSwitchedMsg {
	vStore, err := variant.Load()
	if err != nil {
		return variantSwitchedMsg{err: err}
	}
	if rotate {
		next, err := vStore.Rotate(cli)
		if err != nil {
			return variantSwitchedMsg{err: fmt.Errorf("rotate failed: %w", err)}
		}
		return variantSwitchedMsg{note: fmt.Sprintf("rotated %s to @%s", cli, next.Name), cli: cli, name: next.Name}
	}
	if err := vStore.Switch(cli, name); err != nil {
		return variantSwitchedMsg{err: fmt.Errorf("switch failed: %w", err)}
	}
	return variantSwitchedMsg{note: fmt.Sprintf("switched %s to @%s", cli, name), cli: cli, name: name}
}

func targetIDFor(targets []newChatTarget, cli, name string) string {
	wantVariant := name
	if name == "" || name == "standard" {
		for _, t := range targets {
			if t.cli == cli && (t.variant == "" || t.variant == "standard") {
				return t.id
			}
		}
		return ""
	}
	for _, t := range targets {
		if t.cli == cli && t.variant == wantVariant {
			return t.id
		}
	}
	return ""
}

func (s *sessionsScreen) applyVariantSwitched(msg variantSwitchedMsg) tea.Cmd {
	if msg.err != nil {
		s.note = msg.err.Error()
		return s.newChatTargetsCmd()
	}
	s.note = msg.note
	if p := s.accountPicker; p != nil {
		p.list.setDefault(msg.cli, msg.name)
	}
	if !msg.picker {
		// A switch on the clis screen follows the new default only for the CLI already picked.
		if cur, ok := s.newChatTarget(s.newChatBackend); ok && cur.cli == msg.cli {
			s.repoint = &msg
		}
		return s.newChatTargetsCmd()
	}
	if msg.gen != s.targetsReq {
		// A newer targets load is in flight; follow the switch once it lands.
		if msg.gen > s.switchGen {
			s.repoint = &msg
		}
		return nil
	}
	s.repoint, s.switchGen = nil, msg.gen
	s.newChatTargets = msg.targets
	var save tea.Cmd
	if msg.targetID != "" {
		s.newChatBackend = msg.targetID
		s.savedBackend = msg.targetID
		save = s.bg.track(saveUIStateCmd(msg.targetID))
	}
	s.rebuild()
	return save
}

func (s *sessionsScreen) updateAccountPicker(msg tea.KeyMsg) tea.Cmd {
	p := s.accountPicker
	_, cur := p.list.selected()
	if cur == nil {
		s.accountPicker = nil
		return nil
	}
	switch {
	case key.Matches(msg, s.keys.Up):
		p.list.move(-1)
	case key.Matches(msg, s.keys.Down):
		p.list.move(1)
	case msg.String() == "r":
		return s.pickerSwitchCmd(cur.CLI, "", true)
	case msg.Type == tea.KeyEnter:
		s.accountPicker = nil
		return s.pickerSwitchCmd(cur.CLI, cur.Name, false)
	case msg.String() == "3":
		s.accountPicker = nil
		return tea.Batch(func() tea.Msg { return gotoScreenMsg{id: ScreenManage} }, func() tea.Msg { return manageTabMsg{tab: tabCLIs} })
	case msg.Type == tea.KeyEscape || msg.String() == "q":
		s.accountPicker = nil
	}
	return nil
}

func (p *accountPickerState) View(t *Theme, width, rows int, now time.Time) string {
	return "  " + t.Title.Render("start as") + "\n\n" +
		p.list.view(t, width, max(1, rows), now)
}

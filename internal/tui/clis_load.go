// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// probe says which answers a load asks for anew instead of taking a recent one.
type probe struct{ logins, usage bool }

type clisLoadedMsg struct {
	gen  int
	ask  probe
	clis []account.CLIStatus
	// models is target → default model and effort.
	models map[string]string
	err    error
}

// cliLoginMsg and cliUsageMsg are one profile's answers.
type cliLoginMsg struct {
	gen    int
	target string
	login  account.Login
	err    error
}

type cliUsageMsg struct {
	gen    int
	target string
	usage  account.Usage
}

// load lists every CLI from the caches and then asks them. forget drops what
// is cached about a profile whose login was just replaced.
func (s *clisScreen) load(ask probe, forget *variant.Variant) tea.Cmd {
	s.gen++
	if s.stop != nil {
		s.stop()
	}
	s.loading, s.pending = true, 0
	gen, adapters, cwd := s.gen, s.registry.All(), s.workDir
	return tea.Batch(s.spin.Tick, func() tea.Msg {
		if forget != nil {
			account.Forget(forget)
		}
		ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
		defer cancel()
		clis, err := account.Inventory(ctx, adapters, cwd)
		return clisLoadedMsg{gen: gen, ask: ask, clis: clis, models: loadModels(adapters, clis), err: err}
	})
}

// loadModels reads every installed CLI's default model; one that cannot be read has none.
func loadModels(all []adapter.Adapter, clis []account.CLIStatus) map[string]string {
	installed := slices.DeleteFunc(slices.Clone(all), func(a adapter.Adapter) bool {
		return !slices.ContainsFunc(clis, func(c account.CLIStatus) bool { return c.ID == a.Info().ID && c.Detection.Installed })
	})
	homes, _ := variant.SyncHomes()
	rows, _ := store.Default().ModelRows(installed, all, homes)
	out := map[string]string{}
	for _, r := range rows {
		if v := r.Value(); v != (store.ModelDef{}) {
			out[r.Target] = v.String()
		}
	}
	return out
}

// probes asks every installed CLI about each of its profiles, each in its own
// command so a slow one holds up nobody.
func (s *clisScreen) probes(ask probe) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	s.stop, s.list.asking = cancel, map[string]bool{}
	gen := s.gen
	var cmds []tea.Cmd
	for _, c := range s.list.clis {
		a, ok := s.registry.ByID(c.ID)
		if !ok || !c.Detection.Installed {
			continue
		}
		for _, p := range c.Profiles {
			if p.IsPreset() {
				continue
			}
			v := p.Variant
			s.list.asking[v.Target()] = true
			cmds = append(cmds, func() tea.Msg {
				l, err := account.LoginFor(ctx, a, &v, ask.logins)
				return cliLoginMsg{gen: gen, target: v.Target(), login: l, err: err}
			})
			if account.ReportsPlan(v.CLI) {
				cmds = append(cmds, func() tea.Msg {
					return cliUsageMsg{gen: gen, target: v.Target(), usage: account.UsageFor(ctx, &v, ask.usage)}
				})
			}
		}
	}
	s.pending = len(cmds)
	return tea.Batch(cmds...)
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/variant"
)

// startNewChat acts on the action row: it hands the terminal to the picked
// CLI, the same as resuming does.
func (s *sessionsScreen) startNewChat() tea.Cmd {
	// A default nobody picked or saved may be a CLI that is not there.
	if !s.detected && !s.backendChosen && s.newChatBackend != s.savedBackend {
		s.note = "looking for installed CLIs…"
		return nil
	}
	backend := s.newChatBackend
	remember := s.bg.track(saveUIStateCmd(backend))
	target, ok := s.newChatTarget(backend)
	if !ok {
		s.note = "no adapter for " + backend
		return nil
	}
	if target.err != nil {
		s.note = target.label + ": " + target.err.Error()
		return nil
	}
	a, ok := adapter.ByID(target.cli)
	if !ok {
		s.note = "no adapter for " + target.cli
		return nil
	}
	// LaunchCommand looks the binary up on disk, and Getwd stats the cwd.
	cwd := s.workDir
	// A target a direct launch would pick resolves like one, failover included;
	// one the user picked launches exactly that variant.
	resolve := !s.backendChosen && (target.isDefault || target.id == s.bound[target.cli])
	launchCmd := func() tea.Msg {
		spec, err := a.LaunchCommand(cwd, nil)
		if err != nil {
			return resumeFailedMsg{err: fmt.Errorf("%s: %w", target.label, err)}
		}
		var env []string
		var note string
		if target.variant != "" && !resolve {
			env, err = profileEnv(target.cli, target.variant)
		} else if vStore, lerr := variant.Load(); lerr != nil {
			err = lerr
		} else {
			_, env, err = launch.Prepare(vStore, target.cli, "", cwd, nil, func(v *variant.Variant, explicit bool) *variant.Variant {
				v, note = account.Failover(context.Background(), vStore, v, explicit)
				return v
			})
		}
		if err != nil {
			return resumeFailedMsg{err: fmt.Errorf("%s: %w", target.label, err)}
		}
		return resumeMsg{cli: target.cli, env: env, spec: spec, note: note}
	}
	s.resuming = true
	s.setNote("starting " + target.label + "…")
	return tea.Sequence(remember, launchCmd)
}

// resumeSession plans the resume off the event loop, saying so meanwhile: a
// keychain lookup can take seconds, and enter is ignored until it lands.
func (s *sessionsScreen) resumeSession(a adapter.Adapter, sess adapter.Session) tea.Cmd {
	if cmd := s.goToLive(sess); cmd != nil {
		return cmd
	}
	s.resuming = true
	s.setNote("resuming " + sess.CLI + "…")
	return resumeCmd(a, sess)
}

// onNewChat reports whether the cursor is on the action row.
func (s *sessionsScreen) onNewChat() bool {
	return s.cursor >= 0 && s.cursor < len(s.rows) && s.rows[s.cursor].isNewChat
}

// cycleBackend steps the action row's backend, wrapping in both directions.
func (s *sessionsScreen) cycleBackend(delta int) {
	ids := s.newChatTargetIDs()
	if len(ids) == 0 {
		return
	}
	i := slices.Index(ids, s.newChatBackend)
	if i < 0 {
		i = 0
	}
	s.newChatBackend = ids[((i+delta)%len(ids)+len(ids))%len(ids)]
	s.backendChosen = true
}

// defaultNewChatBackend picks the default variant for the first installed CLI,
// falling back to the first target when no custom default is set.
func (s *sessionsScreen) defaultNewChatBackend() string {
	if targets := s.launchTargets(); len(targets) > 0 {
		firstCLI := targets[0].cli
		for _, target := range targets {
			if target.cli == firstCLI && target.isDefault {
				return target.id
			}
		}
		for _, target := range targets {
			if target.isDefault {
				return target.id
			}
		}
		return targets[0].id
	}
	return "claude"
}

// launchTargets are the new-chat targets of installed CLIs: all of them until
// detection lands, or when it found none.
func (s *sessionsScreen) launchTargets() []newChatTarget {
	var out []newChatTarget
	for _, t := range s.newChatTargets {
		if s.installed == nil || s.installed[t.cli] {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return s.newChatTargets
	}
	return out
}

type newChatTarget struct {
	id    string
	label string
	cli   string
	// variant names the variant to resolve at launch; "" resolves like a direct
	// launch would, "standard" pins the blueprint.
	variant   string
	env       []string
	err       error
	isDefault bool
}

type newChatTargetsMsg struct {
	targets   []newChatTarget
	bound     map[string]string
	installed map[string]bool
	gen       int
}

// preferBound seats the action row on the account the startup folder is bound
// to, ahead of the saved choice, until the user picks one.
func (s *sessionsScreen) preferBound() {
	if s.backendChosen {
		return
	}
	if cur, ok := s.newChatTarget(s.newChatBackend); ok && s.bound[cur.cli] != "" {
		s.newChatBackend = s.bound[cur.cli]
	}
}

// boundTargets names, per CLI, the target the folder's project binding picks.
func boundTargets(targets []newChatTarget, cwd string) map[string]string {
	vStore, err := variant.Load()
	if err != nil || cwd == "" {
		return nil
	}
	out := map[string]string{}
	for _, t := range targets {
		if _, done := out[t.cli]; done {
			continue
		}
		if name := vStore.Bound(t.cli, cwd); name != "" {
			out[t.cli] = targetIDFor(targets, t.cli, name)
		}
	}
	return out
}

// newChatTargetsCmd resolves every variant's environment (which can shell out
// to the keychain) and which CLIs are installed off the event loop.
func (s *sessionsScreen) newChatTargetsCmd() tea.Cmd {
	s.targetsReq++
	gen := s.targetsReq
	cwd := s.workDir
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
		installed := map[string]bool{}
		for id, d := range adapter.DetectAll(ctx, adapter.All()) {
			installed[id] = d.Installed
		}
		cancel()
		targets := loadNewChatTargets()
		return newChatTargetsMsg{targets: targets, bound: boundTargets(targets, cwd), installed: installed, gen: gen}
	}
}

// adapterTargets is the picker before variants resolve: one plain entry per
// registered CLI, no disk and no keychain.
func adapterTargets() []newChatTarget {
	all := adapter.All()
	targets := make([]newChatTarget, 0, len(all))
	for _, a := range all {
		cli := a.Info().ID
		targets = append(targets, newChatTarget{id: cli, label: cli, cli: cli})
	}
	return targets
}

func loadNewChatTargets() []newChatTarget {
	targets := make([]newChatTarget, 0)
	vStore, _ := variant.Load()
	if vStore == nil {
		vStore = &variant.Store{}
	}
	for _, a := range adapter.All() {
		cli := a.Info().ID
		variants := vStore.ForCLI(cli)
		for _, v := range variants {
			vCopy := v
			env, envErr := variantEnv(&vCopy)
			var id, label, variantName string
			if v.IsStandard {
				id = cli
				label = cli
				if len(variants) > 1 {
					label = cli + " (standard)"
					variantName = "standard"
				}
			} else {
				variantName = v.Name
				if cli == "claude" && v.Home == "" && len(v.Env) > 0 {
					id = "preset:" + v.Name
					label = v.Name
				} else if v.Home != "" || v.TokenRef != "" {
					id = fmt.Sprintf("account:%s:%s", cli, v.Name)
					label = fmt.Sprintf("%s (@%s)", cli, v.Name)
				} else {
					id = fmt.Sprintf("variant:%s:%s", cli, v.Name)
					label = fmt.Sprintf("%s (@%s)", cli, v.Name)
				}
			}
			targets = append(targets, newChatTarget{
				id:        id,
				label:     label,
				cli:       cli,
				variant:   variantName,
				env:       env,
				err:       envErr,
				isDefault: v.Default,
			})
		}
	}
	return targets
}

// variantEnv is what launching v adds to or changes in swrm's environment,
// resolved by launch.Env as a direct launch is: a $VAR never reads a parent
// preset's leftovers.
func variantEnv(v *variant.Variant) ([]string, error) {
	if v == nil || v.IsStandard {
		return nil, nil
	}
	base := os.Environ()
	env, err := launch.Env(base, v, nil)
	if err != nil {
		return nil, err
	}
	have := make(map[string]string, len(base))
	for _, kv := range base {
		k, val, _ := strings.Cut(kv, "=")
		have[k] = val
	}
	var out []string
	for _, kv := range env {
		k, val, _ := strings.Cut(kv, "=")
		if old, ok := have[k]; !ok || old != val {
			out = append(out, kv)
		}
	}
	return out, nil
}

func (s *sessionsScreen) newChatTarget(id string) (newChatTarget, bool) {
	for _, target := range s.newChatTargets {
		if target.id == id || target.id == "preset:"+id || target.id == "variant:"+id || target.id == "account:"+id || target.label == id {
			return target, true
		}
	}
	// Fallback matching: if id is a bare CLI name (e.g. "antigravity" or "claude")
	// match the first target for that CLI.
	for _, target := range s.newChatTargets {
		if target.cli == id {
			return target, true
		}
	}
	return newChatTarget{}, false
}

// newChatTargetIDs are the ids the action row can start on.
func (s *sessionsScreen) newChatTargetIDs() []string {
	targets := s.launchTargets()
	ids := make([]string, 0, len(targets))
	for _, target := range targets {
		ids = append(ids, target.id)
	}
	return ids
}

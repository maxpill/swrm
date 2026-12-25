// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package wizard is the guided first-run setup: detect CLIs, import
// existing config, install what's missing, walk through auth, bootstrap the
// shared layer, and finish with a doctor pass. Every step is skippable and
// individually re-runnable.
package wizard

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/doctor"
	"github.com/maxpill/swrm/internal/install"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
	"github.com/maxpill/swrm/internal/variant"
)

var executable = os.Executable

type Step struct {
	Name string
	Desc string
	Run  func(ctx context.Context, l store.Layout) error
}

func Steps() []Step {
	return []Step{
		{"detect", "find installed CLIs", stepDetect},
		{"import", "adopt existing skills into the canonical store", stepImport},
		{"install", "install missing CLIs", stepInstall},
		{"auth", "walk through each CLI's login", stepAuth},
		{"bootstrap", "create the shared layer (store, guard policy)", stepBootstrap},
		{"alias", "add a short `s` shell alias for swrm", stepAlias},
		{"doctor", "final health check", stepDoctor},
	}
}

func stepNames() []string {
	var out []string
	for _, s := range Steps() {
		out = append(out, s.Name)
	}
	return out
}

// Run executes all steps, or a single one when name != "".
func Run(ctx context.Context, name string) error {
	l := store.Default()
	if err := l.Init(); err != nil {
		return err
	}
	steps := Steps()
	if name != "" {
		for _, s := range steps {
			if s.Name == name {
				return s.Run(ctx, l)
			}
		}
		return fmt.Errorf("unknown step %q — expected %s", name, strings.Join(stepNames(), ", "))
	}
	fmt.Println("swrm setup — every step is optional; re-run any later with `swrm wizard --step <name>`")
	for _, s := range steps {
		fmt.Printf("\n── %s: %s\n", s.Name, s.Desc)
		if err := s.Run(ctx, l); err != nil {
			fmt.Fprintf(os.Stderr, "  step failed: %v (continuing)\n", err)
		}
	}
	fmt.Println("\nsetup done — run `swrm` to open the session browser")
	return nil
}

func stepDetect(ctx context.Context, l store.Layout) error {
	dets := detectAll(ctx)
	for _, a := range adapter.All() {
		state := "not installed"
		if det := dets[a.Info().ID]; det.Installed {
			state = det.Version
		}
		fmt.Printf("  %-14s %s\n", a.Info().ID, state)
	}
	return nil
}

// detectTimeout bounds asking the CLIs for their versions, as doctor and handoff do.
var detectTimeout = 10 * time.Second

func detectAll(ctx context.Context) map[string]adapter.Detection {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	return adapter.DetectAll(ctx, adapter.All())
}

// detected gives up on a CLI whose --version hangs.
func detected(ctx context.Context) []adapter.Installed {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	return adapter.InstalledAll(ctx)
}

func stepImport(ctx context.Context, l store.Layout) error {
	if !ask("  scan your CLIs' skill dirs and copy skills into the store? [Y/n] ", true) {
		return nil
	}
	seen := map[string]bool{}
	imported := 0
	installed := detected(ctx)
	err := l.Locked(ctx, func() error {
		for _, in := range installed {
			dir := in.Adapter.ConfigTargets().SkillsDir
			if dir == "" || seen[dir] {
				continue
			}
			seen[dir] = true
			results, err := l.ImportSkills(dir)
			if err != nil {
				continue
			}
			for _, r := range results {
				if r.Action == "imported" {
					fmt.Printf("  imported %s (from %s)\n", r.Skill, r.From)
					imported++
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("  %d skill(s) imported\n", imported)
	return nil
}

func stepInstall(ctx context.Context, l store.Layout) error {
	dets := detectAll(ctx)
	for _, a := range adapter.All() {
		if dets[a.Info().ID].Installed {
			continue
		}
		id := a.Info().ID
		recipe := a.Descriptor().Install
		if recipe == nil || recipe.InstallCmd == "" {
			continue
		}
		if !ask(fmt.Sprintf("  %s is not installed — install it now? (%s) [y/N] ", id, recipe.InstallCmd), false) {
			continue
		}
		c := install.ShellCmd(ctx, recipe.InstallCmd)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "  install failed: %v — see %s\n", err, recipe.DocsURL)
		}
	}
	return nil
}

// stepAuth sequences the login flow of each CLI not signed in yet — swrm never
// touches credentials itself. The login argv comes from each adapter's
// Descriptor so adding a CLI does not require touching this file.
func stepAuth(ctx context.Context, l store.Layout) error {
	for _, in := range detected(ctx) {
		id := in.Adapter.Info().ID
		args := in.Adapter.Descriptor().LoginArgs
		if len(args) == 0 {
			continue
		}
		standard := variant.StandardBlueprint(id)
		if login, err := account.LoginFor(ctx, in.Adapter, &standard, true); err == nil && login.SignedIn {
			fmt.Printf("  %s: %s\n", id, account.Status{Variant: standard, Login: login}.Who())
			continue
		}
		env, err := account.EnvErr(&standard)
		if err != nil {
			return err
		}
		argv := append([]string{in.Adapter.Info().Binary}, args...)
		if !ask(fmt.Sprintf("  run %s's login now? (`%s`) [y/N] ", id, strings.Join(argv, " ")), false) {
			continue
		}
		c := exec.CommandContext(ctx, in.Detection.BinaryPath, args...)
		c.Env = env
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "  %s login failed: %v\n", id, err)
		}
	}
	return nil
}

// rmRoot matches a recursive rm that names `/`, `~` or `$HOME` (or its contents) among its paths.
const rmRoot = `rm(?: -[A-Za-z]+| --[a-z-]+)* (?:-[A-Za-z]*[rR][A-Za-z]*|--recursive)(?: -[A-Za-z]+| --[a-z-]*)*(?: [^;&|\n ]+)* (?:/|~|\$HOME|\$\{HOME\})/?\*?(?: [^;&|\n]*)?`

// regexTargets are the hook CLIs: a regex never reaches OpenCode's permission map, so its rules are written there as exact globs (a `*` would match `/tmp/build`).
var regexTargets = []string{"claude", "codex", "antigravity", "cursor"}

var starterPolicyRules = []hooks.Rule{
	{
		ID: "catastrophic-fs", Decision: hooks.Deny, Message: "catastrophic filesystem command",
		Match: []string{
			"dd *of=/dev/sd*", "dd *of=/dev/hd*", "dd *of=/dev/vd*", "dd *of=/dev/xvd*", "dd *of=/dev/nvme*", "dd *of=/dev/mmcblk*",
			"dd *of=/dev/disk*", "dd *of=/dev/rdisk*", "dd *of=/dev/loop*", "dd *of=/dev/md*", "dd *of=/dev/dm-*", "dd *of=/dev/mapper/*",
			"mkfs*", "*diskutil eraseDisk*",
		},
	},
	{ID: "catastrophic-rm", Decision: hooks.Deny, Message: "recursive delete of / or the home directory", MatchType: "regex", Targets: regexTargets, Match: []string{rmRoot}},
	{
		ID: "catastrophic-rm-opencode", Decision: hooks.Deny, Message: "recursive delete of / or the home directory", Targets: []string{"opencode"},
		Match: []string{"rm -rf /", "rm -fr /", "rm -rf ~", "rm -fr ~", "rm -rf $HOME", "rm -fr $HOME"},
	},
	{ID: "system-power", Decision: hooks.Deny, Message: "system power command", Match: []string{"shutdown*", "reboot*", "halt*"}},
	{
		ID: "force-push-bundled", Decision: hooks.Ask, Message: "force push rewrites remote history — confirm, or use --force-with-lease", MatchType: "regex", Targets: regexTargets,
		Match: []string{`git( -c [^ ]+)* push( [^;&|\n]*)? (-[A-Za-z]*f[A-Za-z]*|--force|\+[^ ]+)( [^;&|\n]*)?`},
	},
	{
		ID: "force-push", Decision: hooks.Ask, Message: "force push rewrites remote history — confirm, or use --force-with-lease", Targets: []string{"opencode"},
		Match: []string{"git push -f", "git push -f *", "git push --force", "git push --force *", "git push * -f", "git push * -f *", "git push * --force", "git push * --force *", "git push +*", "git push * +*"},
	},
}

func writeStarterPolicy(ctx context.Context, l store.Layout) error {
	return l.Locked(ctx, func() error {
		p := &hooks.Policy{}
		for _, r := range starterPolicyRules {
			if err := p.Add(r); err != nil {
				return err
			}
		}
		return l.SaveHookPolicy(p)
	})
}

func stepBootstrap(ctx context.Context, l store.Layout) error {
	if _, err := os.Stat(l.HookPolicyPath()); os.IsNotExist(err) {
		if ask("  create a starter guard policy (catastrophic-command deny list)? [Y/n] ", true) {
			if err := writeStarterPolicy(ctx, l); err != nil {
				return err
			}
			fmt.Println("  wrote", l.HookPolicyPath())
		}
	} else {
		fmt.Println("  guard policy already exists")
	}
	m, err := store.LoadManifest(l.ManifestPath())
	if err != nil {
		return err
	}
	primary, pick := m.Rules.PrimaryCLI(), ""
	if !m.Exists {
		if pick = pickRulesPrimary(detected(ctx)); pick != "" {
			primary = pick
		}
	}
	rules := "the primary instructions file"
	if a, ok := adapter.ByID(primary); ok {
		rules = a.ConfigTargets().RulesFile
	}
	fmt.Printf("  sync is two-way: skills and MCP servers found in any CLI are copied into the store,\n"+
		"  then the store's skills, servers, guard policy and the rules in %s\n"+
		"  are written into every installed CLI (to see the changes first: swrm sync --dry-run)\n", rules)
	if !ask("  run `swrm sync` now? [Y/n] ", true) {
		return nil
	}
	if pick != "" {
		if err := setRulesPrimary(ctx, l, pick); err != nil {
			return err
		}
		fmt.Printf("  [rules] primary = %q in %s: %s is the rules file every CLI gets\n", pick, l.ManifestPath(), rules)
	}
	self, err := executable()
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, self, "sync")
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}

// pickRulesPrimary is the CLI whose instructions file a first sync should
// push when claude, the default, has none: the first installed CLI that has
// one. "" keeps the default.
func pickRulesPrimary(installed []adapter.Installed) string {
	has := func(in adapter.Installed) bool {
		data, err := os.ReadFile(in.Adapter.ConfigTargets().RulesFile)
		return err == nil && strings.TrimSpace(string(data)) != ""
	}
	for _, in := range installed {
		if in.Adapter.Info().ID == store.DefaultRulesPrimary && has(in) {
			return ""
		}
	}
	for _, in := range installed {
		if in.Adapter.Info().ID != store.DefaultRulesPrimary && in.Adapter.ConfigTargets().RulesFile != "" && has(in) {
			return in.Adapter.Info().ID
		}
	}
	return ""
}

// setRulesPrimary creates the manifest naming primary, unless one appeared meanwhile.
func setRulesPrimary(ctx context.Context, l store.Layout, primary string) error {
	return l.Locked(ctx, func() error {
		m, err := store.LoadManifest(l.ManifestPath())
		if err != nil || m.Exists {
			return err
		}
		m.Rules.Primary = primary
		return m.Save(l.ManifestPath())
	})
}

// stepAlias offers the one-keystroke alias. An unsupported shell or a name
// that already means something is reported and skipped, never forced.
func stepAlias(ctx context.Context, l store.Layout) error {
	st, err := install.AliasStatus(install.DefaultAliasName)
	if err != nil {
		fmt.Println(" ", err)
		return nil
	}
	switch {
	case st.Installed:
		fmt.Printf("  `%s` already aliased to swrm in %s\n", st.Name, st.Shell.RC)
		return nil
	case st.Conflict != "":
		fmt.Printf("  skipping — %s\n  (pick another name with `swrm alias <name>`)\n", st.Conflict)
		return nil
	}
	if !ask(fmt.Sprintf("  add `%s` as a short alias for swrm in %s? [Y/n] ", st.Name, st.Shell.RC), true) {
		return nil
	}
	st, changed, err := install.InstallAlias(st.Name, false)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("  wrote %s — open a new shell or `source %s`\n", st.Line, st.Shell.RC)
	}
	return nil
}

func stepDoctor(ctx context.Context, l store.Layout) error {
	for _, c := range doctor.Run(ctx, l) {
		cli := c.CLI
		if cli == "" {
			cli = "system"
		}
		fmt.Printf("  %s %-12s %-10s %s\n", c.Status.Symbol(), cli, c.Name, c.Detail)
	}
	return nil
}

// stdin is shared across asks: a fresh Scanner per question would buffer
// ahead and silently swallow the answers to every question after the first
// when stdin is a pipe or file.
var stdin = bufio.NewScanner(os.Stdin)

// ask takes the default on an empty line; end of input means nobody is there, so no.
func ask(prompt string, def bool) bool {
	fmt.Print(prompt)
	if !stdin.Scan() {
		fmt.Println()
		return false
	}
	s := strings.ToLower(strings.TrimSpace(stdin.Text()))
	if s == "" {
		return def
	}
	return s == "y" || s == "yes"
}

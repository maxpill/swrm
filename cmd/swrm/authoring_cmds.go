// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// runMCP handles `swrm mcp list|add|edit|remove`.
func runMCP(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: swrm mcp list|add|edit|remove")
	}
	switch args[0] {
	case "add":
		return runMCPAdd(args[1:], false)
	case "edit":
		return runMCPAdd(args[1:], true)
	case "remove", "rm":
		return runMCPRemove(args[1:])
	case "list":
		if err := noArgs("mcp list", args[1:]); err != nil {
			return err
		}
		defs, err := store.Default().LoadMCPDefs()
		if err != nil {
			return err
		}
		for _, name := range defs.Names() {
			def := defs.Servers[name]
			target := def.URL
			if target == "" {
				target = def.Command + " " + strings.Join(def.Args, " ")
			}
			fmt.Printf("%-24s %s\n", name, target)
		}
		return nil
	}
	return unknownSub("mcp", args[0])
}

// runSkill handles `swrm skill new|edit|remove`.
func runSkill(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: swrm skill new|edit|remove")
	}
	switch args[0] {
	case "new":
		return runSkillNew(args[1:])
	case "edit":
		return runSkillEdit(args[1:])
	case "remove", "rm":
		return runSkillRemove(args[1:])
	}
	return unknownSub("skill", args[0])
}

// runItem handles `swrm command|agent list|edit|remove`. Both are single
// markdown files in the store, in Claude Code's format; sync converts them.
func runItem(kind string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: swrm %s list|edit|remove", kind)
	}
	l := store.Default()
	list, path, remove := l.Commands, l.CommandPath, l.RemoveCommand
	if kind == "agent" {
		list, path, remove = l.Agents, l.AgentPath, l.RemoveAgent
	}
	switch args[0] {
	case "list", "ls":
		if err := noArgs(kind+" list", args[1:]); err != nil {
			return err
		}
		names, err := list()
		if err != nil {
			return err
		}
		for _, n := range names {
			fmt.Println(n)
		}
		return nil
	case "edit":
		name, sync, err := parseEditArgs(kind+" edit", args[1:])
		if err != nil {
			return err
		}
		p := path(name)
		if _, err := os.Stat(p); err != nil {
			return fmt.Errorf("no %s %q in the store", kind, name)
		}
		return editStoreFile(l, p, sync)
	case "remove", "rm":
		name, yes, sync, err := parseNameArgs(kind+" remove", args[1:])
		if err != nil {
			return err
		}
		if !yes && !confirm("move "+kind+" "+name+" out of the store?") {
			return nil
		}
		holders := itemHolders(l, kind, name)
		var dest string
		if err := l.Locked(context.Background(), func() (err error) {
			dest, err = remove(name)
			return err
		}); err != nil {
			return err
		}
		fmt.Printf("moved %s → %s\n", name, dest)
		noteHolders(name, holders)
		return syncAfterChange(l, sync)
	}
	return unknownSub(kind, args[0])
}

// itemHolders is who else has name, asked before the removal and outside the store lock.
func itemHolders(l store.Layout, kind, name string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return l.Holders(kind, name, adapter.InstalledAll(ctx))
}

func noteHolders(name string, holders []string) {
	if len(holders) > 0 {
		fmt.Printf("note: %s still holds its own copy of %s; remove it there too, or the next sync adopts it again\n", strings.Join(holders, ", "), name)
	}
}

// stdinReader is shared so successive prompts over a pipe read consecutive
// lines instead of each losing the previous reader's buffered input.
var stdinReader *bufio.Reader

func confirm(prompt string) bool {
	fmt.Print(prompt)
	if stdinReader == nil {
		stdinReader = bufio.NewReader(os.Stdin)
	}
	line, _ := stdinReader.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// runMCPAdd handles `swrm mcp add` and `swrm mcp edit`.
func runMCPAdd(args []string, editing bool) error {
	opts, err := parseMCPWriteArgs(args, editing)
	if err != nil {
		return err
	}
	l := store.Default()
	if editing {
		defs, err := l.LoadMCPDefs()
		if err != nil {
			return err
		}
		existing, ok := defs.Get(opts.Name)
		if !ok {
			return fmt.Errorf("no MCP server %q in the store — `swrm mcp list` shows what is there", opts.Name)
		}
		fmt.Printf("  before  %s\n  after   %s\n", existing.Describe(), mergeMCPEdit(existing, opts).Describe())
		if !opts.Yes && !confirm("update "+opts.Name+"?") {
			return nil
		}
	}

	err = l.EditMCPDefs(context.Background(), func(d *store.MCPDefs) error {
		def := store.MCPDef{Command: opts.Command, Args: opts.Args, URL: opts.URL, Env: opts.Env}
		existing, exists := d.Get(opts.Name)
		switch {
		case editing && !exists:
			return fmt.Errorf("no MCP server %q in the store — `swrm mcp list` shows what is there", opts.Name)
		case editing:
			def = mergeMCPEdit(existing, opts)
		case exists:
			return fmt.Errorf("MCP server %q already exists — change it with `swrm mcp edit %s`", opts.Name, opts.Name)
		}
		return d.Set(opts.Name, def)
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s %s → %s\n", verb(editing), opts.Name, l.MCPFile())
	return syncAfterChange(l, opts.Sync)
}

// mergeMCPEdit applies an edit's flags over an existing definition. Absent
// flags leave a field alone; that is the difference between editing and
// redefining.
func mergeMCPEdit(existing store.MCPDef, opts mcpWriteOptions) store.MCPDef {
	def := store.MCPDef{Command: opts.Command, Args: opts.Args, URL: opts.URL, Env: opts.Env}
	if opts.Command == "" && opts.URL == "" {
		def.Command, def.URL = existing.Command, existing.URL
	}
	if len(opts.Args) == 0 && opts.URL == "" {
		def.Args = existing.Args
	}
	if len(opts.Env) == 0 {
		def.Env = existing.Env
	}
	return def
}

func verb(editing bool) string {
	if editing {
		return "updated"
	}
	return "added"
}

// runMCPRemove handles `swrm mcp remove <name>`.
func runMCPRemove(args []string) error {
	name, yes, sync, err := parseNameArgs("mcp remove", args)
	if err != nil {
		return err
	}
	l := store.Default()
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return err
	}
	def, ok := defs.Get(name)
	if !ok {
		return fmt.Errorf("no MCP server %q in the store", name)
	}
	fmt.Printf("  %s  %s\n", name, def.Describe())
	if !yes && !confirm("remove "+name+" from the store?") {
		return nil
	}
	holders := itemHolders(l, "mcp", name)
	if err := l.EditMCPDefs(context.Background(), func(d *store.MCPDefs) error {
		d.Remove(name)
		return nil
	}); err != nil {
		return err
	}
	fmt.Printf("removed %s\n", name)
	noteHolders(name, holders)
	return syncAfterChange(l, sync)
}

// runSkillNew handles `swrm skill new <name>`.
func runSkillNew(args []string) error {
	opts, err := parseSkillNewArgs(args)
	if err != nil {
		return err
	}
	l := store.Default()
	var path string
	err = l.Locked(context.Background(), func() (err error) {
		path, err = l.CreateSkill(opts.Name, opts.Description)
		return err
	})
	if err != nil {
		return err
	}
	fmt.Println(path)
	if opts.Edit {
		if _, err := openInEditor(path); err != nil {
			return err
		}
	}
	return syncAfterChange(l, opts.Sync)
}

// runSkillEdit prints a skill's path and opens it in $VISUAL or $EDITOR —
// swrm is not going to guess an editor.
func runSkillEdit(args []string) error {
	name, sync, err := parseEditArgs("skill edit", args)
	if err != nil {
		return err
	}
	if !store.ValidSkillName(name) {
		return fmt.Errorf("%q is not a skill name", name)
	}
	l := store.Default()
	path := l.SkillPath(name)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("no skill %q in the store", name)
	}
	return editStoreFile(l, path, sync)
}

// runSkillRemove handles `swrm skill remove <name>`.
func runSkillRemove(args []string) error {
	name, yes, sync, err := parseNameArgs("skill remove", args)
	if err != nil {
		return err
	}
	l := store.Default()
	if !yes && !confirm("move skill "+name+" out of the store?") {
		return nil
	}
	holders := itemHolders(l, "skill", name)
	var dest string
	err = l.Locked(context.Background(), func() (err error) {
		dest, err = l.RemoveSkill(name)
		return err
	})
	if err != nil {
		return err
	}
	// Moved, not deleted: a skill is hand-written work.
	fmt.Printf("moved %s → %s\n", name, dest)
	noteHolders(name, holders)
	return syncAfterChange(l, sync)
}

// editStoreFile opens one of the store's files and syncs once it is saved.
func editStoreFile(l store.Layout, path string, sync syncMode) error {
	fmt.Println(path)
	opened, err := openInEditor(path)
	if err != nil {
		return err
	}
	if !opened && sync == syncAuto {
		sync = syncSkipped
	}
	return syncAfterChange(l, sync)
}

// openInEditor reports whether there was an editor to open path in.
func openInEditor(path string) (bool, error) {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if strings.TrimSpace(editor) == "" {
		fmt.Fprintf(os.Stderr, "swrm: set $VISUAL or $EDITOR to open it here; the file is above\n")
		return false, nil
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...) //nolint:gosec // the user's own editor, by their own name
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return true, cmd.Run()
}

// runPolicy handles the `swrm policy` verbs.
func runPolicy(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("swrm policy list|add|remove|test")
	}
	l := store.Default()
	switch args[0] {
	case "list":
		if err := noArgs("policy list", args[1:]); err != nil {
			return err
		}
		return runPolicyList(l)
	case "add":
		return runPolicyAdd(l, args[1:])
	case "remove":
		return runPolicyRemove(l, args[1:])
	case "test":
		return runPolicyTest(l, args[1:])
	}
	return unknownSub("policy", args[0])
}

func runPolicyList(l store.Layout) error {
	p, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		return err
	}
	if len(p.Rules) == 0 {
		fmt.Println("no guard rules — swrm policy add --id <id> --deny --match '<pattern>'")
		return nil
	}
	for _, r := range p.Rules {
		targets := "all CLIs"
		if len(r.Targets) > 0 {
			targets = strings.Join(r.Targets, ",")
		}
		kind := r.MatchType
		if kind == "" {
			kind = "glob"
		}
		fmt.Printf("%-20s %-5s %-5s %-12s %s\n",
			r.ID, r.Decision, kind, targets, strings.Join(r.Match, "  "))
	}
	return nil
}

func runPolicyAdd(l store.Layout, args []string) error {
	rule, sync, err := parsePolicyAddArgs(args)
	if err != nil {
		return err
	}
	var p *hooks.Policy
	err = l.Locked(context.Background(), func() (err error) {
		if p, err = hooks.Load(l.HookPolicyPath()); err != nil {
			return err
		}
		if err := p.Add(rule); err != nil {
			return err
		}
		return l.SaveHookPolicy(p)
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s %s %s\n", rule.Decision, rule.ID, strings.Join(rule.Match, " "))
	// Show what it does to its own patterns, so a rule is never saved without
	// its author seeing it fire once.
	cli := "claude"
	if len(rule.Targets) > 0 {
		cli = rule.Targets[0]
	}
	for _, pat := range rule.Match {
		fmt.Printf("  %s → %s\n", pat, p.ExplainFor(cli, hooks.ContractOf(appRegistry, cli), pat).Summary())
	}
	return syncAfterChange(l, sync)
}

func runPolicyRemove(l store.Layout, args []string) error {
	id, sync, err := parseEditArgs("policy remove", args)
	if err != nil {
		return fmt.Errorf("%w — swrm policy list shows the rule ids", err)
	}
	err = l.Locked(context.Background(), func() error {
		p, err := hooks.Load(l.HookPolicyPath())
		if err != nil {
			return err
		}
		if !p.RemoveByID(id) {
			return fmt.Errorf("no rule %q", id)
		}
		return l.SaveHookPolicy(p)
	})
	if err != nil {
		return err
	}
	fmt.Printf("removed %s\n", id)
	return syncAfterChange(l, sync)
}

// runPolicyTest evaluates a command against the policy without running it.
//
// Exit codes mirror the hook contract — 0 allow, 1 ask, 2 deny — so this is
// scriptable, and so a policy can be checked in CI rather than discovered the
// next time someone runs the command it was meant to stop.
// Any failure exits 2, like the hook runtime: exit 1 is "ask", and an error
// read as "ask" would pass a check that never ran.
func runPolicyTest(l store.Layout, args []string) error {
	opts, err := parsePolicyTestArgs(args)
	if err != nil {
		policyTestFailed(err)
	}
	p, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		policyTestFailed(err)
	}
	trace := p.ExplainFor(opts.CLI, hooks.ContractOf(appRegistry, opts.CLI), opts.Command)
	fmt.Printf("%s\t%s\n", opts.Command, trace.Summary())
	if a, ok := appRegistry.ByID(opts.CLI); ok {
		if where := p.NativeSummary(opts.CLI, a.ConfigTargets(), trace); where != "" {
			fmt.Println("  " + where)
		}
	}
	if opts.Verbose {
		for _, st := range trace.Steps {
			switch {
			case st.Skipped != "":
				fmt.Printf("  skip   %-20s %s\n", st.RuleID, st.Skipped)
			case st.Matched:
				fmt.Printf("  match  %-20s %s (%s)\n", st.RuleID, st.Decision, st.Pattern)
			default:
				fmt.Printf("  miss   %-20s %s\n", st.RuleID, st.Decision)
			}
		}
	}
	switch trace.Verdict.Decision {
	case hooks.Deny:
		os.Exit(2)
	case hooks.Ask:
		os.Exit(1)
	}
	return nil
}

func policyTestFailed(err error) {
	fmt.Fprintln(os.Stderr, "swrm:", err)
	os.Exit(2)
}

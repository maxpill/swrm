// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// swrm — one launcher for all your agentic coding CLIs.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/adapter/cursor"
	"github.com/maxpill/swrm/internal/adapter/opencode"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/guard/budgetguard"
	"github.com/maxpill/swrm/internal/guard/usageguard"
	"github.com/maxpill/swrm/internal/install"
	"github.com/maxpill/swrm/internal/tui"
	"github.com/maxpill/swrm/internal/variant"
	"github.com/maxpill/swrm/internal/wizard"
)

var version = "dev"

// appRegistry is constructed once at startup and passed to every backend
// operation that needs adapter metadata. It exists so command files and
// the TUI can call shared code without reaching for a package-global
// registry.
var appRegistry adapter.Registry

// clis constructs every adapter swrm drives, in registry order.
var clis = []struct {
	id    string
	build func() adapter.Adapter
}{
	{"claude", func() adapter.Adapter { return claude.New() }},
	{"codex", func() adapter.Adapter { return codex.New() }},
	{"opencode", func() adapter.Adapter { return opencode.New() }},
	{"antigravity", func() adapter.Adapter { return antigravity.New() }},
	{"cursor", func() adapter.Adapter { return cursor.New() }},
}

func init() {
	// A hook call runs before every agent tool call and builds only its own CLI's adapter.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		return
	}
	all := make([]adapter.Adapter, len(clis))
	for i, c := range clis {
		all[i] = c.build()
	}
	appRegistry = adapter.MustNewRegistry(all...)
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "hook" {
		runHook(args[1:])
		return
	}
	// Adapters from the typed registry are also registered globally, so adapter.All() sees them.
	for _, a := range appRegistry.All() {
		adapter.Register(a)
	}
	guard.Register(usageguard.New())
	guard.Register(budgetguard.New())
	if len(args) == 0 {
		if err := tui.Run(tui.Options{Registry: appRegistry}); err != nil {
			fatal(err)
		}
		return
	}

	if printCommandHelp(args) {
		return
	}

	switch args[0] {
	case "-":
		if err := resumeLast(args[1:]); err != nil {
			fatal(err)
		}
	case "sessions":
		if err := listSessions(args[1:]); err != nil {
			fatal(err)
		}
	case "blame":
		if err := runBlame(args[1:]); err != nil {
			fatal(err)
		}
	case "race":
		if err := runRace(args[1:]); err != nil {
			fatal(err)
		}
	case "loop":
		if err := runLoop(args[1:]); err != nil {
			fatal(err)
		}
	case "live":
		if err := runLive(args[1:]); err != nil {
			fatal(err)
		}
	case "watch":
		if err := runWatch(args[1:]); err != nil {
			fatal(err)
		}
	case "sync":
		if err := runSync(args[1:]); err != nil {
			fatal(err)
		}
	case "store":
		if err := runStore(args[1:]); err != nil {
			fatal(err)
		}
	case "memory":
		if err := runMemory(args[1:]); err != nil {
			fatal(err)
		}
	case "stats":
		if err := runStats(args[1:]); err != nil {
			fatal(err)
		}
	case "mcp":
		if err := runMCP(args[1:]); err != nil {
			fatal(err)
		}
	case "model":
		if err := runModel(args[1:]); err != nil {
			fatal(err)
		}
	case "skill":
		if err := runSkill(args[1:]); err != nil {
			fatal(err)
		}
	case "command", "agent":
		if err := runItem(args[0], args[1:]); err != nil {
			fatal(err)
		}
	case "install":
		if err := runInstall(false, args[1:]); err != nil {
			fatal(err)
		}
	case "update":
		if err := runInstall(true, args[1:]); err != nil {
			fatal(err)
		}
	case "export":
		if err := runExport(args[1:]); err != nil {
			fatal(err)
		}
	case "handoff":
		if err := runHandoff(args[1:]); err != nil {
			fatal(err)
		}
	case "ask":
		if err := runAsk(args[1:]); err != nil {
			fatal(err)
		}
	case "a2a":
		if err := runA2A(args[1:]); err != nil {
			fatal(err)
		}
	case "fork":
		if err := runFork(args[1:]); err != nil {
			fatal(err)
		}
	case "policy":
		if err := runPolicy(args[1:]); err != nil {
			fatal(err)
		}
	case "config":
		if err := runConfig(args[1:]); err != nil {
			fatal(err)
		}
	case "search":
		if err := runSearch(args[1:]); err != nil {
			fatal(err)
		}
	case "trash":
		if err := runTrash(args[1:]); err != nil {
			fatal(err)
		}
	case "doctor":
		if err := runDoctor(args[1:]); err != nil {
			fatal(err)
		}
	case "alias":
		if err := runAlias(args[1:]); err != nil {
			fatal(err)
		}
	case "self-update":
		if len(args) > 1 {
			fatal(fmt.Errorf("swrm self-update takes no arguments (got %q)", args[1:]))
		}
		if err := install.SelfUpdate(context.Background(), version); err != nil {
			fatal(err)
		}
	case "wizard":
		step, err := parseWizardArgs(args[1:])
		if err != nil {
			fatal(err)
		}
		if err := wizard.Run(context.Background(), step); err != nil {
			fatal(err)
		}
	case "completion":
		if err := runCompletion(args[1:]); err != nil {
			fatal(err)
		}
	case "version", "--version", "-v":
		fmt.Println("swrm", version)
	case "help", "--help", "-h":
		usage()
	case "profile":
		if err := runProfile(args[1:]); err != nil {
			fatal(err)
		}
	default:
		// "<cli>" or "<cli>@<profile>"
		cliID, variantName, err := parseTarget(args[0])
		if err != nil {
			fatal(err)
		}
		if a, ok := adapter.ByID(cliID); ok {
			passthrough(a, variantName, args[1:])
			return
		}
		// Direct variant shortcut: `swrm minimax` -> claude with minimax variant
		if vStore, err := variant.Load(); err == nil {
			v, ok, err := vStore.FindAny(args[0])
			if err != nil {
				fatal(err)
			}
			if ok {
				if a, ok := adapter.ByID(v.CLI); ok {
					passthrough(a, v.Name, args[1:])
					return
				}
			}
		}
		fmt.Fprintf(os.Stderr, "swrm: unknown command or CLI %q\n\n", args[0])
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(tui.Logo())
	fmt.Print("\nswrm — one launcher for all your agentic coding CLIs\n")
	for _, sec := range helpSections {
		fmt.Printf("\n%s\n", sec.title)
		for _, c := range sec.cmds {
			fmt.Print(c.lines)
		}
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "swrm:", err)
	os.Exit(1)
}

// interruptible is a context ctrl-C, SIGTERM or SIGHUP cancels, so a write
// stops at its next safe point instead of halfway; a second ctrl-C kills.
func interruptible() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

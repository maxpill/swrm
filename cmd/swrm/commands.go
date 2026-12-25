// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"slices"
	"strings"
)

// command is one top-level subcommand: usage() prints its lines, `swrm <name>
// --help` prints only them, and `swrm completion` completes names, subs and flags.
type command struct {
	names []string
	subs  []string
	lines string
	// syncs marks a command that changes the store and takes syncFlags.
	syncs bool
}

var syncFlags = []string{"--sync", "--no-sync"}

const syncFlagsHelp = `                                    --sync writes the change to every CLI, --no-sync leaves it in the
                                    store; without either it is written when sync on launch is on
`

type section struct {
	title string
	cmds  []command
}

var helpSections = []section{
	{"Launch", []command{
		{names: []string{"-"}, lines: "  swrm - [--any]       resume the most recent session in this project; fails when there is none\n                       (--any: the most recent anywhere)\n"},
		{lines: `  swrm                 open the session browser (TUI; ? for keys)
  swrm <cli>[@profile] [--variant|--preset NAME] [--env NAME=VALUE]... [--] [args…]
                                    launch a CLI directly (claude, codex, opencode, antigravity, cursor)
`},
		{names: []string{"sessions"}, lines: "  swrm sessions [--json]            print the unified session list\n"},
		{names: []string{"live"}, lines: "  swrm live [--json]                sessions running now: working, needs you, or done (claude, codex)\n  swrm live --notify=on|off         whether an open swrm posts a notification when one stops (default on)\n"},
		{names: []string{"watch"}, lines: "  swrm watch                        notify when a running session needs you or is done (ctrl+c stops)\n"},
		{names: []string{"race"}, lines: `  swrm race "<task>" <cli>[@profile] <cli>[@profile]… [--test CMD] [--base REF]
                                    the same task for several agents, each in a new tab and a git worktree of its own
  swrm race list                    races and their agents
  swrm race show <id> [--test[=CMD]] [--json]
                                    state, time, cost and changes of each agent; --test runs the test command in each worktree
  swrm race diff <id> <agent>       what an agent changed
  swrm race pick <id> <agent> [--force]
                                    stage its changes in this checkout for you to commit
  swrm race clean <id> [--force] [--yes]
                                    remove the worktrees and branches; conversations stay
`},
		{names: []string{"loop"}, subs: []string{"list", "show", "change", "stop", "resume", "rm"}, lines: `  swrm loop "<prompt>" <cli>[@profile][=N]… [--until 07:00|8h] [--rounds N] [--round-limit 1h]
                                    repeat the prompt in N agents, unattended, every permission prompt answered
                                    with yes (the guard still applies); it goes on after this terminal closes.
                                    A prompt of - is read from stdin. Two agents or more get a git worktree each:
                                    --here shares this folder, --worktrees always makes them
      [--same-chat]                 one conversation per agent instead of a new one each round
      [--until-done]                let an agent end its rounds when nothing is left to do
      [--no-awake]                  let the Mac fall asleep
  swrm loop list                    loops and what they do now
  swrm loop show <id> [--json]      rounds, time, cost, changes and answers of each agent
  swrm loop change <id> [--prompt "<prompt>"|-] [--until 07:00|8h|never] [--rounds N] [--add <cli>[@profile][=N]]…
                                    change a loop, also while it runs; a new prompt counts from the next round
  swrm loop stop <id> [agent] [--after-round]
                                    end it, or one agent, now or once the running rounds are done
  swrm loop resume <id> [agent] [--until 07:00|8h]
                                    go on with a loop that ended or was cut off, or start one agent again
  swrm loop rm <id> [--force]       delete a loop that ended, with its worktrees; keeps work you have not taken
                                    unless --force; conversations stay
`},
		{names: []string{"blame"}, lines: `  swrm blame <file>[:line[-line]] [--json]
                                    which conversation wrote each line: exact, likely (it stands in a shell
                                    command naming the file, or blanks differ) or near (a bare bracket, taken
                                    from its neighbours). It cannot see what sed or a formatter changed,
                                    codex sub-agents, or past line 1000 of one edit
`},
		{names: []string{"search"}, lines: "  swrm search <query>  full-text search across every transcript (--limit N, --json, --reindex to rebuild)\n"},
		{names: []string{"export"}, lines: "  swrm export <cli>/<id> [-o path] [-f]  render a session to markdown (-o - for stdout, -f to overwrite)\n"},
		{names: []string{"handoff"}, lines: "  swrm handoff <cli>/<id> --to <cli>[@profile] [--note TEXT] [--summarize] [--mode auto|native|prompt] [--full] [--print] [--dry-run]\n                                    continue a session in another CLI as its own history (--print: show what it gets; --dry-run: prepare only)\n"},
		{names: []string{"fork"}, lines: "  swrm fork <cli>/<id> [--at <anchor>]  branch a conversation (--list shows anchors)\n"},
	}},
	{"Agents asking agents", []command{
		{names: []string{"ask"}, lines: `  swrm ask <cli>[@profile] "task" [-] [--dir D] [--write] [--timeout 20m] [--json]
                                    run a task in claude, codex or antigravity and print the answer; it can
                                    only read unless --write (-: add stdin to the task)
  swrm ask --continue <cli>/<id> "task"  the next turn of that conversation
  swrm ask <url> "task" [--context ID]   ask an A2A agent
`},
		{names: []string{"a2a"}, subs: []string{"serve"}, lines: `  swrm a2a serve <cli>[@profile] --dir D [--write] [--port 7420] [--timeout 20m]
                                    offer that CLI in that folder as an A2A agent on 127.0.0.1
`},
	}},
	{"Profiles (accounts & providers)", []command{
		{names: []string{"profile"}, subs: []string{"list", "show", "add", "edit", "copy", "rename", "remove", "default", "rotate", "login", "token", "usage", "bind", "unbind", "failover"}, lines: `  swrm profile [list] [--json]      every CLI and profile: who is signed in, plan and limits
  swrm profile show|add|edit|copy|rename|remove|default <cli>@<name>
                                    add makes an account with a home of its own, or a provider
                                    with --env NAME=VALUE,NAME=$VAR; also --home, --desc, --current
  swrm profile login|token <cli>@<name>
  swrm profile usage [<cli>@<name>] plan use; without a target, every installed CLI's profiles
  swrm profile rotate <cli>         make the next account the default
  swrm profile bind|unbind <cli>@<name> [dir]
                                    start as this profile in a folder and below it
  swrm profile failover <cli>@<name> <name,…|none>
                                    accounts to fall back to once the plan limit is hit
`},
	}},
	{"Shared config", []command{
		{names: []string{"sync"}, lines: `  swrm sync            two-way: pull adds/edits/deletes from every CLI into the
                       store, then push it to all of them (--dry-run, --adopt, --reconcile, --auto=on|off)
                       once it has run, launches and store changes sync by themselves;
                       a command that changes the store takes --sync and --no-sync
`},
		{names: []string{"store"}, subs: []string{"import", "skills"}, lines: `  swrm store import    adopt existing skills into the canonical store
  swrm store skills    list skills in the store
`},
		{names: []string{"memory"}, subs: []string{"list", "show", "check", "fix", "new", "edit", "search", "sync"}, lines: `  swrm memory list|show|check|fix|new|edit|search|sync [<name>]
                                    manage, inspect and synchronize personal memory across CLIs
`},
		{names: []string{"config"}, subs: []string{"export", "import"}, syncs: true, lines: `  swrm config export [-o path]      bundle the whole config to one JSON file (redacts secrets)
                                    --gist or --repo owner/name --path p uploads it via gh
                                    --memory includes personal memory (left out by default)
  swrm config import <path|gist|->  merge a bundle back in (--force, --dry-run, --yes;
                                    --prune-skills moves store skills the bundle lacks to backups;
                                    --memory imports personal memory, refused without it)
`},
		{names: []string{"doctor"}, lines: "  swrm doctor [--fix] [--json]      health check; --fix runs the sync it would suggest\n"},
		{names: []string{"trash"}, subs: []string{"list", "restore", "purge"}, lines: "  swrm trash list|restore|purge     recoverable session cleanup\n"},
	}},
	{"Models, MCP, skills & guard policy", []command{
		{names: []string{"model"}, subs: []string{"list", "set", "unset"}, syncs: true, lines: `  swrm model [list]                 the default model and effort of every CLI and profile
  swrm model set <cli>[@profile] <model> [--effort LEVEL]
  swrm model unset <cli>[@profile]  back to the CLI's own default
`},
		{names: []string{"mcp"}, subs: []string{"list", "add", "edit", "remove"}, syncs: true, lines: "  swrm mcp list|add|edit|remove <name>   define an MCP server (--cmd/--url, --env NAME)\n"},
		{names: []string{"skill"}, subs: []string{"new", "edit", "remove"}, syncs: true, lines: "  swrm skill new|edit|remove <name>      author a skill in the store\n"},
		{names: []string{"command"}, subs: []string{"list", "edit", "remove"}, syncs: true, lines: "  swrm command list|edit|remove <name>   slash commands shared with every CLI\n"},
		{names: []string{"agent"}, subs: []string{"list", "edit", "remove"}, syncs: true, lines: "  swrm agent list|edit|remove <name>     subagents shared with every CLI\n"},
		{names: []string{"policy"}, subs: []string{"list", "add", "remove", "test"}, syncs: true, lines: `  swrm policy list|add|remove            guard rules
  swrm policy test [--cli NAME] [-v] [--] <command>
                                         what the guard would do (exit 0 allow, 1 ask, 2 deny)
`},
	}},
	{"Setup & maintenance", []command{
		{names: []string{"wizard"}, lines: "  swrm wizard [--step <name>]       guided setup (detect/import/install/auth/bootstrap/alias/doctor)\n"},
		{names: []string{"alias"}, lines: "  swrm alias [<name>] [--remove] [--force]  add a short shell alias for swrm (default: s;\n                                    --force shadows an existing command of that name)\n"},
		{names: []string{"install"}, syncs: true, lines: "  swrm install [<cli>…]             install CLIs (vendor channels) and give them the shared config\n"},
		{names: []string{"update"}, lines: "  swrm update [<cli>…] | --all [--yes]\n                                    update CLIs, with versions before and after\n"},
		{names: []string{"stats"}, lines: "  swrm stats [--today|--week|--month] [--json] [--refresh-prices]\n                                    cross-CLI usage & cost\n"},
		{names: []string{"completion"}, subs: completionShells, lines: "  swrm completion zsh|bash|fish     print a shell completion script\n"},
		{names: []string{"self-update"}, lines: "  swrm self-update                  update swrm itself\n"},
		{names: []string{"version"}, lines: "  swrm version                      print version\n"},
	}},
}

func lookupCommand(name string) (command, bool) {
	for _, s := range helpSections {
		for _, c := range s.cmds {
			if slices.Contains(c.names, name) {
				return c, true
			}
		}
	}
	return command{}, false
}

// unknownSub is the error for a subcommand that is not one of c's.
func unknownSub(cmd, got string) error {
	c, _ := lookupCommand(cmd)
	return fmt.Errorf("unknown %s subcommand %q — expected %s", cmd, got, strings.Join(c.subs, ", "))
}

func isHelpFlag(a string) bool { return a == "-h" || a == "--help" }

// asksHelp finds a help flag after a positional argument. One after a flag may
// be that flag's value (`--arg -h`), and `policy test` takes a command line.
func asksHelp(args []string) bool {
	if args[0] == "policy" && args[1] == "test" {
		return false
	}
	for i := 2; i < len(args) && args[i] != "--"; i++ {
		if isHelpFlag(args[i]) && !strings.HasPrefix(args[i-1], "-") {
			return true
		}
	}
	return false
}

// printCommandHelp handles `swrm <cmd> -h`; it reports whether it did.
func printCommandHelp(args []string) bool {
	if len(args) < 2 {
		return false
	}
	c, ok := lookupCommand(args[0])
	if !ok {
		return false
	}
	if !isHelpFlag(args[1]) && (len(args) < 3 || !isHelpFlag(args[2]) || !slices.Contains(c.subs, args[1])) && !asksHelp(args) {
		return false
	}
	fmt.Print(c.lines)
	if c.syncs {
		fmt.Print(syncFlagsHelp)
	}
	return true
}

// parseWizardArgs accepts --step <name> or --step=<name> and rejects anything else.
func parseWizardArgs(args []string) (string, error) {
	step := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--step":
			if i+1 >= len(args) {
				return "", fmt.Errorf("--step needs a step name")
			}
			i++
			step = args[i]
		case strings.HasPrefix(a, "--step="):
			step = strings.TrimPrefix(a, "--step=")
		default:
			return "", fmt.Errorf("swrm wizard: unknown argument %q — expected --step <name>", a)
		}
	}
	return step, nil
}

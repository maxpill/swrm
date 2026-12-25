// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
	"github.com/maxpill/swrm/internal/variant"
)

// Argument parsing lives here, separated from the commands that act on it,
// so the decisions can be tested without writing files, deleting anything or
// touching credentials. The commands themselves stay thin.
//
// Errors name what was attempted and what to do instead: these are the
// messages a user sees when a command refuses to run.

// splitFlags turns --flag=value into --flag value for the named flags. It
// steps over a flag's own value and stops at --, so `--arg --port=3` and a
// server's command line pass through as typed.
func splitFlags(args []string, valued ...string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(out, args[i:]...)
		}
		if slices.Contains(valued, a) {
			out = append(out, a)
			if i++; i < len(args) {
				out = append(out, args[i])
			}
			continue
		}
		if name, val, ok := strings.Cut(a, "="); ok && slices.Contains(valued, name) {
			out = append(out, name, val)
			continue
		}
		out = append(out, a)
	}
	return out
}

// noArgs refuses what a command that takes no arguments was given.
func noArgs(cmd string, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("swrm %s takes no arguments (got %q)", cmd, args[0])
	}
	return nil
}

// trashAction is a parsed `swrm trash …` invocation.
type trashAction struct {
	Verb string // "list" | "restore" | "purge"
	CLI  string // restore
	ID   string // restore
	Days int    // purge; 0 means everything
}

// parseTrashArgs validates before anything is deleted. purge defaults to 30
// days rather than everything, because the destructive reading of a bare
// verb should never be the default.
func parseTrashArgs(args []string) (trashAction, error) {
	if len(args) == 0 {
		return trashAction{Verb: "list"}, nil
	}
	switch args[0] {
	case "list", "ls":
		return trashAction{Verb: "list"}, nil

	case "restore":
		if len(args) < 2 {
			return trashAction{}, fmt.Errorf(
				"swrm trash restore needs an entry: `swrm trash restore <cli>/<session-id>` (`swrm trash list` shows them)")
		}
		cli, id, ok := strings.Cut(args[1], "/")
		if !ok || cli == "" || id == "" {
			return trashAction{}, fmt.Errorf(
				"expected <cli>/<session-id>, got %q — `swrm trash list` shows the exact keys", args[1])
		}
		return trashAction{Verb: "restore", CLI: cli, ID: id}, nil

	case "purge":
		days := 30
		if len(args) > 1 {
			n, err := strconv.Atoi(args[1])
			if err != nil {
				return trashAction{}, fmt.Errorf(
					"swrm trash purge takes a number of days, got %q (0 purges everything)", args[1])
			}
			if n < 0 {
				return trashAction{}, fmt.Errorf("days cannot be negative, got %d", n)
			}
			days = n
		}
		return trashAction{Verb: "purge", Days: days}, nil
	}
	return trashAction{}, fmt.Errorf("unknown: swrm trash %s — expected list, restore or purge", args[0])
}

// syncOptions is a parsed `swrm sync …`.
type syncOptions struct {
	DryRun    bool
	Adopt     bool
	Reconcile bool
	Auto      string // "" | "on" | "off"
}

func parseSyncArgs(args []string) (syncOptions, error) {
	var o syncOptions
	for _, a := range args {
		switch {
		case a == "--dry-run" || a == "-n":
			o.DryRun = true
		case a == "--adopt":
			o.Adopt = true
		case a == "--reconcile":
			o.Reconcile = true
		case strings.HasPrefix(a, "--auto="):
			o.Auto = strings.TrimPrefix(a, "--auto=")
			if o.Auto != "on" && o.Auto != "off" {
				return o, fmt.Errorf("swrm sync %s — expected --auto=on or --auto=off", a)
			}
		default:
			return o, fmt.Errorf("unknown flag %q for swrm sync — "+
				"expected --dry-run, --adopt, --reconcile or --auto=on|off", a)
		}
	}
	if o.Auto != "" && (o.DryRun || o.Adopt || o.Reconcile) {
		return o, fmt.Errorf("swrm sync --auto sets the on-launch switch and syncs nothing — " +
			"run it on its own")
	}
	return o, nil
}

// syncMode is what a command that changed the store does next. The zero value
// syncs when the user has opted in to that.
type syncMode int

const (
	syncAuto syncMode = iota
	syncForced
	syncSkipped
)

// read takes --sync and --no-sync; it reports whether a was one of them.
func (m *syncMode) read(a string) bool {
	switch a {
	case "--sync":
		*m = syncForced
	case "--no-sync":
		*m = syncSkipped
	default:
		return false
	}
	return true
}

// statsOptions is a parsed `swrm stats …`.
type statsOptions struct {
	Range         string // "" | "today" | "week" | "month"
	RefreshPrices bool
	JSON          bool
}

func parseStatsArgs(args []string) (statsOptions, error) {
	var o statsOptions
	for _, a := range args {
		switch a {
		case "--today", "--week", "--month":
			next := strings.TrimPrefix(a, "--")
			if o.Range != "" && o.Range != next {
				return o, fmt.Errorf("pick one range: --%s and --%s conflict", o.Range, next)
			}
			o.Range = next
		case "--refresh-prices":
			o.RefreshPrices = true
		case "--json":
			o.JSON = true
		default:
			return o, fmt.Errorf(
				"unknown flag %q for swrm stats — expected --today, --week, --month, --json or --refresh-prices", a)
		}
	}
	return o, nil
}

// searchOptions is a parsed `swrm search …`.
type searchOptions struct {
	Query   string
	Reindex bool
	Limit   int
	JSON    bool
}

func parseSearchArgs(args []string) (searchOptions, error) {
	o := searchOptions{Limit: 25}
	var terms []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--reindex", "-r":
			o.Reindex = true
		case "--json":
			o.JSON = true
		case "--limit":
			if i+1 >= len(args) {
				return o, fmt.Errorf("--limit needs a number")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return o, fmt.Errorf("--limit %q is not a count", args[i])
			}
			o.Limit = n
		case "--":
			terms = append(terms, args[i+1:]...)
			i = len(args)
		default:
			if v, ok := strings.CutPrefix(a, "--limit="); ok {
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 {
					return o, fmt.Errorf("--limit %q is not a count", v)
				}
				o.Limit = n
				continue
			}
			// A key:value term is a filter, not a flag — the grammar lives in
			// internal/search so the TUI's filter box and this command cannot
			// disagree about what cli: means.
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown flag %q for swrm search — accepts --reindex, --limit N, --json", a)
			}
			terms = append(terms, a)
		}
	}
	o.Query = strings.Join(terms, " ")
	if o.Query == "" && !o.Reindex {
		return o, fmt.Errorf("swrm search needs something to look for: `swrm search <query>` (or --reindex to rebuild)")
	}
	return o, nil
}

// configExportOptions is a parsed `swrm config export …`.
type configExportOptions struct {
	Out         string // "" = default filename, "-" = stdout
	WithSecrets bool
	Gist        bool
	Public      bool
	Repo        string // owner/name
	Path        string // path within Repo
	Message     string
	DryRun      bool
	Yes         bool
	ForcePublic bool
	Memory      bool // include personal memory; off by default because bundles get shared
	Force       bool // overwrite an existing output file
}

// Upload reports whether a destination was asked for.
func (o configExportOptions) Upload() bool { return o.Gist || o.Repo != "" }

// parseConfigExportArgs rejects the combinations that would publish real
// credentials before anything has been read off disk.
func parseConfigExportArgs(args []string) (configExportOptions, error) {
	var o configExportOptions
	args = splitFlags(args, "-o", "--out", "--repo", "--path", "--message", "-m")
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func(name string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("swrm config export %s needs a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch a {
		case "-o", "--out":
			o.Out, err = next(a)
		case "--repo":
			o.Repo, err = next(a)
		case "--path":
			o.Path, err = next(a)
		case "--message", "-m":
			o.Message, err = next(a)
		case "--with-secrets":
			o.WithSecrets = true
		case "--gist":
			o.Gist = true
		case "--public":
			o.Public = true
		case "--dry-run", "-n":
			o.DryRun = true
		case "--yes", "-y":
			o.Yes = true
		case "--force-public-secrets":
			o.ForcePublic = true
		case "--memory":
			o.Memory = true
		case "--force", "-f":
			o.Force = true
		default:
			return o, fmt.Errorf("unknown flag %q for swrm config export — expected "+
				"-o path, --with-secrets, --memory, --gist, --public, --repo owner/name, --path, "+
				"--message, --dry-run, --force or --yes", a)
		}
		if err != nil {
			return o, err
		}
	}
	if o.Repo != "" {
		if !strings.Contains(strings.Trim(o.Repo, "/"), "/") {
			return o, fmt.Errorf("--repo takes owner/name, got %q", o.Repo)
		}
		if o.Path == "" {
			return o, fmt.Errorf("--repo needs --path <path-in-repo> — for example --path swrm/config.json")
		}
	}
	if o.Public && !o.Gist {
		return o, fmt.Errorf("--public only applies to --gist")
	}
	if o.Out == "-" && o.Upload() {
		return o, fmt.Errorf("-o - writes the bundle to stdout only; drop it to upload with --gist or --repo")
	}
	if o.Path != "" && o.Repo == "" {
		return o, fmt.Errorf("--path only applies to --repo")
	}
	// A verbatim bundle is a credential file. Publishing one is allowed, but
	// never as a side effect of two flags that each look harmless.
	if o.WithSecrets && (o.Public || o.Repo != "") && !o.ForcePublic {
		where := "--public"
		if o.Repo != "" {
			where = "--repo"
		}
		return o, fmt.Errorf(
			"--with-secrets %s would publish real API keys and tokens — "+
				"pass --force-public-secrets if you mean it", where)
	}
	return o, nil
}

// configImportOptions is a parsed `swrm config import …`.
type configImportOptions struct {
	Source      string // path, "-" for stdin, or a gist url/id
	Force       bool
	PruneSkills bool
	DryRun      bool
	Yes         bool
	Sync        syncMode
	Memory      bool // import personal memory files; refused without it, as export leaves them out
}

func parseConfigImportArgs(args []string) (configImportOptions, error) {
	var o configImportOptions
	for _, a := range args {
		switch {
		case a == "--force" || a == "-f":
			o.Force = true
		case a == "--prune-skills":
			o.PruneSkills = true
		case a == "--memory":
			o.Memory = true
		case a == "--dry-run" || a == "-n":
			o.DryRun = true
		case a == "--yes" || a == "-y":
			o.Yes = true
		case a == "-":
			o.Source = a
		case o.Sync.read(a):
		case strings.HasPrefix(a, "-"):
			return o, fmt.Errorf("unknown flag %q for swrm config import — expected "+
				"--force, --prune-skills, --memory, --dry-run, --yes, --sync or --no-sync", a)
		case o.Source == "":
			o.Source = a
		default:
			return o, fmt.Errorf("swrm config import takes one source, got %q as well", a)
		}
	}
	if o.Source == "" {
		return o, fmt.Errorf("swrm config import needs a source: a file, a gist url or id, or - for stdin")
	}
	return o, nil
}

// parseTarget splits "<cli>[@<name>]". "claude@" is a name left out, not a
// way to write plain claude.
func parseTarget(arg string) (cli, name string, err error) {
	cli, name = variant.ParseTarget(arg)
	if name == "" && strings.Contains(arg, "@") {
		return "", "", fmt.Errorf("%q is missing a name after the @ — expected <cli>@<name>", arg)
	}
	return cli, name, nil
}

// launchArgs is a parsed direct-launch invocation: a variant/preset name, env
// overrides, plus the vendor CLI argv that should still be passed through.
type launchArgs struct {
	Variant string
	Preset  string
	Env     []string
	Args    []string

	variantGiven, presetGiven bool // set even when the name was empty
}

func parseLaunchArgs(args []string) (launchArgs, error) {
	var o launchArgs
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			o.Args = append(o.Args, args[i+1:]...)
			return checkLaunchArgs(o)
		case a == "--variant":
			if i+1 >= len(args) {
				return o, fmt.Errorf("--variant needs a name")
			}
			i++
			o.Variant, o.variantGiven = args[i], true
		case strings.HasPrefix(a, "--variant="):
			o.Variant, o.variantGiven = strings.TrimPrefix(a, "--variant="), true
		case a == "--preset":
			if i+1 >= len(args) {
				return o, fmt.Errorf("--preset needs a name")
			}
			i++
			o.Preset, o.presetGiven = args[i], true
		case strings.HasPrefix(a, "--preset="):
			o.Preset, o.presetGiven = strings.TrimPrefix(a, "--preset="), true
		case a == "--env":
			if i+1 >= len(args) {
				return o, fmt.Errorf("--env needs NAME=VALUE")
			}
			i++
			kv, err := parseLaunchEnv(args[i])
			if err != nil {
				return o, err
			}
			o.Env = append(o.Env, kv)
		case strings.HasPrefix(a, "--env="):
			kv, err := parseLaunchEnv(strings.TrimPrefix(a, "--env="))
			if err != nil {
				return o, err
			}
			o.Env = append(o.Env, kv)
		default:
			// The first argument that is not ours starts the vendor's argv;
			// a later --env or --preset belongs to the vendor CLI.
			o.Args = append(o.Args, args[i:]...)
			return checkLaunchArgs(o)
		}
	}
	return checkLaunchArgs(o)
}

func checkLaunchArgs(o launchArgs) (launchArgs, error) {
	if o.variantGiven && o.Variant == "" || o.presetGiven && o.Preset == "" {
		return o, fmt.Errorf("--variant/--preset needs a name")
	}
	if o.Variant != "" && o.Preset != "" {
		return o, fmt.Errorf("--variant and --preset are alternatives; pick one")
	}
	return o, nil
}

// errLaunchEnv never quotes the entry: it may be a pasted key.
var errLaunchEnv = errors.New("--env takes NAME=VALUE (a NAME holds letters, digits and _, and does not start with a digit)")

func parseLaunchEnv(spec string) (string, error) {
	name, value, ok := strings.Cut(spec, "=")
	if !ok || !store.ValidEnvName(name) {
		return "", errLaunchEnv
	}
	return name + "=" + value, nil
}

// mcpWriteOptions is a parsed `swrm mcp add|edit`.
type mcpWriteOptions struct {
	Name    string
	Command string
	Args    []string
	URL     string
	Env     []string
	Sync    syncMode
	Yes     bool
}

// parseMCPWriteArgs parses `swrm mcp add|edit <name> …`.
//
// A trailing `--` hands the rest to the server as its command line, which is
// how a real invocation with its own flags gets through without fighting this
// parser for them.
func parseMCPWriteArgs(args []string, editing bool) (mcpWriteOptions, error) {
	var o mcpWriteOptions
	args = splitFlags(args, "--cmd", "--command", "--arg", "--url", "--env")
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		switch a {
		case "--":
			rest := args[i+1:]
			if len(rest) == 0 {
				return o, fmt.Errorf("-- needs a command after it")
			}
			o.Command, o.Args = rest[0], rest[1:]
			i = len(args)
		case "--cmd", "--command":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.Command = v
		case "--arg":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.Args = append(o.Args, v)
		case "--url":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.URL = v
		case "--env":
			v, err := next()
			if err != nil {
				return o, err
			}
			// Refused here, before anything touches disk: the store keeps
			// variable names and reads values from the shell at sync time.
			names, err := store.ParseEnvNames(v)
			if err != nil {
				return o, err
			}
			o.Env = append(o.Env, names...)
		case "--yes", "-y":
			o.Yes = true
		default:
			if o.Sync.read(a) {
				continue
			}
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown flag %q for swrm mcp — accepts --cmd, --arg, --url, --env, --sync, --no-sync, --yes", a)
			}
			if o.Name != "" {
				return o, fmt.Errorf("one server at a time, got %q and %q", o.Name, a)
			}
			o.Name = a
		}
	}
	if o.Name == "" {
		return o, fmt.Errorf("swrm mcp add needs a name: `swrm mcp add <name> --cmd <binary>`")
	}
	if !editing && o.Command == "" && o.URL == "" {
		return o, fmt.Errorf("server %q needs --cmd <binary> or --url <endpoint>", o.Name)
	}
	if o.Command != "" && o.URL != "" {
		return o, fmt.Errorf("--cmd and --url are alternatives; pick one")
	}
	return o, nil
}

// parseNameArgs parses the shape shared by the remove verbs.
func parseNameArgs(what string, args []string) (name string, yes bool, sync syncMode, err error) {
	var rest []string
	for _, a := range args {
		if a == "--yes" || a == "-y" {
			yes = true
			continue
		}
		rest = append(rest, a)
	}
	name, sync, err = parseEditArgs(what, rest)
	return name, yes, sync, err
}

// parseEditArgs parses one name and the sync flags.
func parseEditArgs(what string, args []string) (name string, sync syncMode, err error) {
	for _, a := range args {
		switch {
		case sync.read(a):
		case strings.HasPrefix(a, "-"):
			return "", 0, fmt.Errorf("unknown flag %q for swrm %s", a, what)
		case name != "":
			return "", 0, fmt.Errorf("swrm %s takes one name, got %q and %q", what, name, a)
		default:
			name = a
		}
	}
	if name == "" {
		return "", 0, fmt.Errorf("swrm %s needs a name", what)
	}
	return name, sync, nil
}

type skillNewOptions struct {
	Name        string
	Description string
	Edit        bool
	Sync        syncMode
}

func parseSkillNewArgs(args []string) (skillNewOptions, error) {
	var o skillNewOptions
	args = splitFlags(args, "--description", "-d")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--description", "-d":
			if i+1 >= len(args) {
				return o, fmt.Errorf("--description needs a value")
			}
			i++
			o.Description = args[i]
		case "--edit", "-e":
			o.Edit = true
		default:
			if o.Sync.read(a) {
				continue
			}
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown flag %q for swrm skill new — accepts --description, --edit, --sync, --no-sync", a)
			}
			if o.Name != "" {
				return o, fmt.Errorf("one skill at a time, got %q and %q", o.Name, a)
			}
			o.Name = a
		}
	}
	if o.Name == "" {
		return o, fmt.Errorf("swrm skill new needs a name: `swrm skill new my-skill`")
	}
	return o, nil
}

// parsePolicyAddArgs parses `swrm policy add …` into a rule.
func parsePolicyAddArgs(args []string) (hooks.Rule, syncMode, error) {
	var r hooks.Rule
	var sync syncMode
	decisions := 0
	args = splitFlags(args, "--id", "--match", "-m", "--message", "--target")
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		switch a {
		case "--id":
			v, err := next()
			if err != nil {
				return r, sync, err
			}
			r.ID = v
		case "--match", "-m":
			v, err := next()
			if err != nil {
				return r, sync, err
			}
			r.Match = append(r.Match, v)
		case "--message":
			v, err := next()
			if err != nil {
				return r, sync, err
			}
			r.Message = v
		case "--target":
			v, err := next()
			if err != nil {
				return r, sync, err
			}
			r.Targets = append(r.Targets, v)
		case "--regex":
			r.MatchType = "regex"
		case "--deny":
			r.Decision, decisions = hooks.Deny, decisions+1
		case "--ask":
			r.Decision, decisions = hooks.Ask, decisions+1
		case "--allow":
			r.Decision, decisions = hooks.Allow, decisions+1
		default:
			if sync.read(a) {
				continue
			}
			return r, sync, fmt.Errorf("unknown argument %q for swrm policy add — "+
				"needs --id, one of --deny/--ask/--allow, and --match", a)
		}
	}
	if decisions != 1 {
		return r, sync, fmt.Errorf("a rule needs exactly one of --deny, --ask or --allow")
	}
	if r.ID == "" {
		return r, sync, fmt.Errorf("a rule needs --id so it can be edited or removed later")
	}
	if len(r.Match) == 0 {
		return r, sync, fmt.Errorf("a rule needs at least one --match pattern")
	}
	return r, sync, nil
}

type policyTestOptions struct {
	Command string
	CLI     string
	Verbose bool
}

func parsePolicyTestArgs(args []string) (policyTestOptions, error) {
	o := policyTestOptions{CLI: "claude"}
	var words []string
parse:
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			words = args[i+1:]
			break parse
		case a == "--cli" || strings.HasPrefix(a, "--cli="):
			name, hasValue := strings.CutPrefix(a, "--cli=")
			if !hasValue {
				if i+1 >= len(args) {
					return o, fmt.Errorf("--cli needs a name")
				}
				i++
				name = args[i]
			}
			if !slices.Contains(variant.SupportedCLIs, name) {
				return o, fmt.Errorf("--cli %q is not one of %s", name, strings.Join(variant.SupportedCLIs, ", "))
			}
			o.CLI = name
		case a == "-v" || a == "--verbose":
			o.Verbose = true
		case strings.HasPrefix(a, "-"):
			return o, fmt.Errorf("unknown flag %q for swrm policy test — accepts --cli NAME and -v; put the command after --", a)
		default:
			// The command starts here; its own flags are not ours.
			words = args[i:]
			break parse
		}
	}
	o.Command = strings.Join(words, " ")
	if o.Command == "" {
		return o, fmt.Errorf("swrm policy test needs a command: `swrm policy test 'rm -rf /'`")
	}
	return o, nil
}

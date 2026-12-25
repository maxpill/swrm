// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/configbundle"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
	"github.com/maxpill/swrm/internal/variant"
)

var profileUsage = map[string]string{
	"show":     "<cli>@<name>",
	"add":      "<cli>@<name> [--env NAME=VALUE,NAME=$VAR] [--home DIR] [--desc TEXT] [--current]",
	"edit":     "<cli>@<name> [--env …] [--home DIR] [--desc TEXT]",
	"copy":     "<cli>@<name> <new name>",
	"rename":   "<cli>@<name> <new name>",
	"remove":   "<cli>@<name>",
	"default":  "<cli>@<name>",
	"rotate":   "<cli>",
	"login":    "<cli>@<name>",
	"token":    "<cli>@<name>",
	"bind":     "<cli>@<name> [dir]",
	"unbind":   "<cli>@<name> [dir]",
	"failover": "<cli>@<name> <name>[,<name>…]|none",
}

// runProfile handles `swrm profile …`: the accounts and providers each CLI can launch as.
func runProfile(args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return profileList(args)
	case "usage":
		return profileUsageCmd(args)
	}
	usage, ok := profileUsage[sub]
	if !ok {
		return unknownSub("profile", sub)
	}
	usageErr := fmt.Errorf("usage: swrm profile %s %s", sub, usage)
	if len(args) == 0 {
		return usageErr
	}
	s, err := variant.Load()
	if err != nil {
		return err
	}
	if sub == "rotate" {
		if len(args) != 1 {
			return usageErr
		}
		next, err := s.Rotate(args[0])
		if err != nil {
			return err
		}
		fmt.Printf("%s now starts as @%s\n", args[0], next.Name)
		return nil
	}

	cli, name, err := parseTarget(args[0])
	if err != nil {
		return err
	}
	if !slices.Contains(variant.SupportedCLIs, cli) {
		return fmt.Errorf("unknown CLI %q — expected %s", cli, strings.Join(variant.SupportedCLIs, ", "))
	}
	if name == "" {
		name = "standard"
	}
	target, rest := cli+"@"+name, args[1:]

	if sub == "add" {
		return profileAdd(s, cli, name, rest)
	}
	v, ok := s.Find(cli, name)
	if !ok {
		return fmt.Errorf("no profile %s — `swrm profile list`", target)
	}
	if want := map[string][2]int{"copy": {1, 1}, "rename": {1, 1}, "bind": {0, 1}, "unbind": {0, 1}, "failover": {1, 1}, "edit": {1, 8}}[sub]; len(rest) < want[0] || len(rest) > want[1] {
		return usageErr
	}
	switch sub {
	case "show":
		return profileShow(*v)

	case "edit":
		return profileEdit(s, *v, rest)

	case "copy":
		newName, err := siblingName(cli, rest[0])
		if err != nil {
			return err
		}
		src := *v
		if src.Home == "" && len(src.Env) == 0 {
			src.Home = variant.DefaultHome(cli, newName)
		}
		c, err := s.Copy(cli, name, newName, src)
		if err != nil {
			return err
		}
		fmt.Printf("copied %s to %s\n", target, c.Target())
		syncProfileHome(*c)
		printNext(*c, false)
		return nil

	case "rename":
		newName, err := siblingName(cli, rest[0])
		if err != nil {
			return err
		}
		if err := s.Rename(cli, name, newName); err != nil {
			return err
		}
		fmt.Printf("renamed %s to %s@%s\n", target, cli, newName)
		if v.Home != "" {
			fmt.Printf("  its home stays at %s: the login is tied to that path\n", v.Home)
		}
		return nil

	case "remove":
		if err := s.Remove(cli, name); err != nil {
			return err
		}
		fmt.Printf("removed %s\n", target)
		if v.Home != "" {
			fmt.Printf("  its sessions and login are still in %s\n", v.Home)
		}
		if v.TokenRef != "" && runtime.GOOS == "darwin" {
			fmt.Printf("  its token is still in the keychain as %q; delete it there if you no longer need it\n", variant.KeychainService(cli, name))
		}
		return nil

	case "default":
		// Switch is SetDefault plus antigravity's credential sync to ~/.gemini.
		if err := s.Switch(cli, name); err != nil {
			return err
		}
		fmt.Printf("%s now starts as @%s\n", cli, name)
		return nil

	case "login":
		return profileLogin(*v)

	case "token":
		return profileToken(s, *v)

	case "bind":
		dir, err := dirArg(rest)
		if err != nil {
			return err
		}
		if err := s.Bind(dir, cli, name); err != nil {
			return err
		}
		fmt.Printf("%s in %s now starts as @%s\n", cli, dir, name)
		return nil

	case "unbind":
		dir, err := dirArg(rest)
		if err != nil {
			return err
		}
		want := ""
		if strings.Contains(args[0], "@") {
			want = name
		}
		was, err := s.Unbind(dir, cli, want)
		if err != nil {
			return err
		}
		fmt.Printf("%s in %s no longer starts as @%s\n", cli, dir, was)
		return nil

	case "failover":
		return profileFailover(s, cli, name, rest[0])
	}
	return nil
}

func dirArg(rest []string) (string, error) {
	dir := "."
	if len(rest) > 0 {
		dir = rest[0]
	}
	return filepath.Abs(dir)
}

// siblingName reads the second name of copy and rename, "new" or "<cli>@new".
func siblingName(cli, arg string) (string, error) {
	if !strings.Contains(arg, "@") {
		return arg, nil
	}
	other, name, err := parseTarget(arg)
	if err != nil {
		return "", err
	}
	if other != cli {
		return "", fmt.Errorf("a %s profile cannot become a %s one", cli, other)
	}
	return name, nil
}

type profileFlags struct {
	desc, home *string
	env        []string
	envSet     bool
	current    bool
}

// parseProfileFlags reads the flags of add and edit. A nil field means the
// flag was absent, so edit leaves that value alone.
func parseProfileFlags(args []string) (profileFlags, error) {
	var f profileFlags
	args = splitFlags(args, "--desc", "--home", "--env")
	for i := 0; i < len(args); i++ {
		flag := args[i]
		if flag == "--current" {
			f.current = true
			continue
		}
		if flag != "--desc" && flag != "--home" && flag != "--env" {
			return f, fmt.Errorf("unknown argument %q (want --env, --home or --desc)", flag)
		}
		if i+1 >= len(args) {
			return f, fmt.Errorf("%s needs a value", flag)
		}
		i++
		val := args[i]
		switch flag {
		case "--desc":
			f.desc = &val
		case "--home":
			f.home = &val
		case "--env":
			env, err := variant.ParseEnvList(val)
			if err != nil {
				return f, err
			}
			f.env, f.envSet = env, true
		}
	}
	return f, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func profileAdd(s *variant.Store, cli, name string, rest []string) error {
	f, err := parseProfileFlags(rest)
	if err != nil {
		return err
	}
	if f.current && cli != "antigravity" {
		return fmt.Errorf("swrm cannot copy the current %s login — add the profile without --current and sign in there", cli)
	}
	v, err := s.Add(variant.Variant{CLI: cli, Name: name, Description: deref(f.desc), Env: f.env, Home: deref(f.home)})
	if err != nil {
		return err
	}
	fmt.Printf("created %s\n", v.Target())
	if v.Home != "" {
		fmt.Printf("  home: %s\n", v.Home)
	}
	syncProfileHome(*v)
	signedIn := false
	if f.current {
		copied, err := variant.ImportAntigravityGlobal(v.Home)
		if err != nil {
			return err
		}
		if signedIn = len(copied) > 0; signedIn {
			fmt.Printf("  copied from ~/.gemini: %s\n  agy 1.5+ keeps its login in the keychain, which is not copied; if it asks to sign in, run `swrm profile login %s`\n", strings.Join(copied, ", "), v.Target())
		} else {
			fmt.Println("  nothing was imported: ~/.gemini holds no credential files")
		}
	}
	printNext(*v, signedIn)
	return nil
}

// printNext names the step that makes a new profile usable.
func printNext(v variant.Variant, signedIn bool) {
	switch {
	case v.IsPreset():
		if _, err := account.EnvErr(&v); err != nil {
			fmt.Printf("\nbefore the first launch: %v\n", err)
			return
		}
		fmt.Printf("\nstart it: swrm %s\n", v.Target())
	case signedIn:
	case variant.DefaultHome(v.CLI, v.Name) == "":
		fmt.Printf("\nnext: swrm profile token %s\n", v.Target())
	default:
		fmt.Printf("\nnext: swrm profile login %s\n", v.Target())
	}
}

func profileEdit(s *variant.Store, v variant.Variant, rest []string) error {
	if v.IsStandard {
		return fmt.Errorf("standard is %s's own login and has nothing to edit — add a profile: swrm profile add %s@<name>", v.CLI, v.CLI)
	}
	f, err := parseProfileFlags(rest)
	if err != nil {
		return err
	}
	if f.current {
		return fmt.Errorf("--current is for `swrm profile add`")
	}
	if f.desc != nil {
		v.Description = *f.desc
	}
	if f.home != nil {
		v.Home = *f.home
	}
	if f.envSet {
		v.Env = f.env
	}
	if err := s.Edit(v.CLI, v.Name, v); err != nil {
		return err
	}
	fmt.Printf("updated %s\n", v.Target())
	syncProfileHome(v)
	return nil
}

func profileFailover(s *variant.Store, cli, name, arg string) error {
	if !account.ReportsPlan(cli) {
		return fmt.Errorf("failover needs to know when a plan is used up, and %s does not say — it works for claude and codex", cli)
	}
	var chain []string
	if arg = strings.TrimSpace(arg); arg != "none" {
		for _, n := range strings.Split(arg, ",") {
			chain = append(chain, strings.TrimSpace(n))
		}
	}
	if err := s.SetFailover(cli, name, chain); err != nil {
		return err
	}
	if len(chain) == 0 {
		fmt.Printf("%s@%s no longer falls back to another profile\n", cli, name)
		return nil
	}
	fmt.Printf("%s@%s falls back to %s once its plan limit is hit\n", cli, name, strings.Join(chain, " → "))
	fmt.Println("note: this uses your own separate accounts — keep it that way.")
	return nil
}

// profileLogin runs the CLI's own login in the profile's environment and says
// who it ended up signed in as.
func profileLogin(v variant.Variant) error {
	a, ok := adapter.ByID(v.CLI)
	if !ok {
		return fmt.Errorf("unknown CLI %q — expected %s", v.CLI, strings.Join(appRegistry.SortedIDs(), ", "))
	}
	cmd, err := account.LoginCmd(a, &v)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// ctrl+c belongs to the login flow; swrm still has to report what came of it.
	// Caught, not ignored: SIG_IGN survives the exec and the login could not be stopped.
	caught := make(chan os.Signal, 1) // full, it drops the rest: Notify never blocks
	signal.Notify(caught, os.Interrupt, syscall.SIGQUIT)
	runErr := cmd.Run()
	signal.Stop(caught)
	account.Forget(&v)
	if runErr != nil {
		return fmt.Errorf("%s login: %w", v.CLI, runErr)
	}
	st := account.Status{Variant: v}
	st.SetLogin(account.LoginFor(context.Background(), a, &v, true))
	switch {
	case st.Unknown != "":
		fmt.Printf("%s: %s\n", v.Target(), st.Unknown)
	case st.Login.SignedOut():
		return fmt.Errorf("%s is still signed out", v.Target())
	default:
		fmt.Printf("%s is signed in: %s\n", v.Target(), joinFields(st.Who(), st.Login.Org, st.Login.Plan))
	}
	return nil
}

// tokenStorage says where variant.SetToken keeps a token on goos.
func tokenStorage(goos, home string) string {
	if goos == "darwin" {
		return "the macOS keychain"
	}
	return filepath.Join(home, ".swrm-token") + " (readable only by you, mode 0600)"
}

// profileToken stores a pre-minted token (e.g. from `claude setup-token`) for
// this profile: in the macOS keychain, elsewhere in a file in its home.
func profileToken(s *variant.Store, v variant.Variant) error {
	if variant.TokenEnv(v.CLI) == "" {
		return fmt.Errorf("%s reads no token from the environment — only claude and cursor profiles take a stored token", v.CLI)
	}
	if v.IsStandard {
		return fmt.Errorf("standard is %s's own login and holds no token — add a profile: swrm profile add %s@<name>", v.CLI, v.CLI)
	}
	if v.CLI == "claude" {
		fmt.Println("run `claude setup-token` in a shell signed in to THAT account, then paste it here.")
	}
	where := tokenStorage(runtime.GOOS, v.Home)
	fmt.Printf("token (input hidden; stored in %s): ", where)
	token, err := readSecretLine()
	if err != nil {
		return err
	}
	if token = strings.TrimSpace(token); token == "" {
		return fmt.Errorf("no token provided")
	}
	if err := s.SetToken(v.CLI, v.Name, token); err != nil {
		return err
	}
	if fresh, ok := s.Find(v.CLI, v.Name); ok {
		account.Forget(fresh)
	}
	fmt.Printf("stored in %s — %s runs on that token\n", where, v.Target())
	return nil
}

// readSecretLine reads one line without echo when stdin is a terminal, and
// plainly when it is piped.
func readSecretLine() (string, error) {
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		b, err := term.ReadPassword(fd)
		fmt.Println()
		return string(b), err
	}
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return "", fmt.Errorf("no token provided")
	}
	return sc.Text(), nil
}

// profileStatuses is the inventory with every installed CLI asked.
// profileStatuses asks every CLI about its profiles, or only cli when it is named.
func profileStatuses(ctx context.Context, cli string) ([]account.CLIStatus, error) {
	cwd, _ := os.Getwd()
	clis, err := account.Inventory(ctx, adapter.All(), cwd)
	if err != nil {
		return nil, err
	}
	if cli != "" {
		clis = slices.DeleteFunc(clis, func(c account.CLIStatus) bool { return c.ID != cli })
	}
	account.Refresh(ctx, adapter.All(), clis, true)
	return clis, nil
}

func profileList(args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return fmt.Errorf("usage: swrm profile list [--json]")
	}
	clis, err := profileStatuses(context.Background(), "")
	if err != nil {
		return err
	}
	now := time.Now()
	if asJSON {
		out := []profileJSON{}
		for _, c := range clis {
			for _, p := range c.Profiles {
				out = append(out, toProfileJSON(p, now))
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	var warnings []string
	for _, c := range clis {
		state := "not installed"
		if c.Detection.Installed {
			state = adapter.VersionToken(c.Detection.Version)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\n", c.ID, state)
		for _, p := range c.Profiles {
			if p.IsStandard && !c.Detection.Installed && len(c.Profiles) == 1 {
				continue
			}
			mark := " "
			if p.Default {
				mark = "★"
			}
			who := ansi.Truncate(p.Who(), 48, "…")
			if who == "" && c.Detection.Installed {
				who = "unknown"
			}
			here := ""
			if p.Here {
				here = "this folder"
			}
			_, _ = fmt.Fprintf(w, "  %s %s\t%s\t%s\t%s\t%s\n", mark, p.Name, who, p.Login.Plan, p.Limit(now), here)
			for _, text := range p.Warnings() {
				warnings = append(warnings, p.Target()+": "+text)
			}
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(warnings) > 0 {
		fmt.Println()
	}
	for _, l := range warnings {
		fmt.Println("! " + l)
	}
	return nil
}

// profileJSON is one profile in `swrm profile list --json`. SignedIn is null
// when the CLI did not say.
type profileJSON struct {
	CLI      string            `json:"cli"`
	Name     string            `json:"name"`
	Kind     string            `json:"kind"` // standard, account or provider
	Default  bool              `json:"default"`
	SignedIn *bool             `json:"signedIn"`
	Account  string            `json:"account,omitempty"`
	Org      string            `json:"org,omitempty"`
	Plan     string            `json:"plan,omitempty"`
	Limits   []profileJSONPlan `json:"limits,omitempty"`
	Home     string            `json:"home,omitempty"`
	Env      []string          `json:"env,omitempty"` // names only
	Failover []string          `json:"failover,omitempty"`
	Folders  []string          `json:"folders,omitempty"`
	Here     bool              `json:"here,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
}

type profileJSONPlan struct {
	Window   string    `json:"window"`
	UsedPct  int       `json:"usedPct"`
	ResetsAt time.Time `json:"resetsAt,omitzero"`
}

func toProfileJSON(p account.Status, now time.Time) profileJSON {
	out := profileJSON{
		CLI: p.CLI, Name: p.Name, Kind: "account", Default: p.Default,
		Account: p.Login.Account, Org: p.Login.Org, Plan: p.Login.Plan,
		Home: p.Home, Env: p.EnvNames(), Failover: p.Failover, Folders: p.Bound, Here: p.Here, Warnings: p.Warnings(),
	}
	switch {
	case p.IsStandard:
		out.Kind = "standard"
	case p.IsPreset():
		out.Kind = "provider"
	}
	if p.Login.Known() {
		out.SignedIn = &p.Login.SignedIn
	}
	for _, w := range p.Usage.Windows {
		out.Limits = append(out.Limits, profileJSONPlan{Window: w.Name, UsedPct: w.Used(now), ResetsAt: w.ResetsAt})
	}
	return out
}

func profileShow(v variant.Variant) error {
	clis, err := profileStatuses(context.Background(), v.CLI)
	if err != nil {
		return err
	}
	var p account.Status
	for _, c := range clis {
		for _, have := range c.Profiles {
			if have.CLI == v.CLI && have.Name == v.Name {
				p = have
			}
		}
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	row := func(label string, values ...string) {
		for i, val := range values {
			if val == "" {
				continue
			}
			if i > 0 {
				label = ""
			}
			_, _ = fmt.Fprintf(w, "  %s\t%s\n", label, val)
		}
	}
	state := p.Target()
	if p.Default {
		state += "  (default)"
	}
	_, _ = fmt.Fprintln(w, state)
	row("about", p.Description)
	row("account", joinFields(p.Who(), p.Login.Plan))
	row("", p.Unknown)
	row("org", p.Login.Org)
	if !p.Login.Expires.IsZero() {
		row("expires", p.Login.Expires.Local().Format("Jan 2 15:04"))
	}
	row("plan", p.Usage.Lines(time.Now())...)
	row("home", p.Home)
	env := make([]string, len(p.Env))
	for i, kv := range p.Env {
		env[i] = configbundle.MaskEnv(kv)
	}
	row("env", env...)
	if p.TokenRef != "" {
		row("token", "stored")
	}
	row("folders", p.Bound...)
	row("failover", strings.Join(p.Failover, " → "))
	row("warning", p.Warnings()...)
	return w.Flush()
}

// profileUsageCmd prints the plan usage of every account, or of one, freshly read.
func profileUsageCmd(args []string) error {
	s, err := variant.Load()
	if err != nil {
		return err
	}
	var vs []variant.Variant
	if len(args) > 1 {
		return fmt.Errorf("usage: swrm profile usage [<cli>@<name>]")
	} else if len(args) == 1 {
		cli, name, err := parseTarget(args[0])
		if err != nil {
			return err
		}
		if name == "" {
			name = "standard"
		}
		v, ok := s.Find(cli, name)
		if !ok {
			return fmt.Errorf("no profile %s@%s — `swrm profile list`", cli, name)
		}
		vs = append(vs, *v)
	} else {
		dets := adapter.DetectAll(context.Background(), adapter.All())
		for _, cli := range variant.SupportedCLIs {
			if dets[cli].Installed {
				vs = append(vs, s.ForCLI(cli)...)
			}
		}
	}
	now := time.Now()
	for _, v := range vs {
		fmt.Println(v.Target())
		if v.IsPreset() {
			fmt.Println("  provider: no plan of its own")
			continue
		}
		lines := account.UsageFor(context.Background(), &v, true).Lines(now)
		if len(lines) == 0 {
			lines = []string{"unknown"}
		}
		for _, l := range lines {
			fmt.Println("  " + l)
		}
	}
	return nil
}

func joinFields(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// syncProfileHome gives a profile with its own home the rules, servers,
// skills and guard hooks before its first launch, when the user has opted in
// to sync. The profile is already saved, so a failure is a warning.
func syncProfileHome(v variant.Variant) {
	if v.Home == "" || (v.CLI != "claude" && v.CLI != "codex") {
		return
	}
	ctx, stop := interruptible()
	defer stop()
	res, err := syncer.Run(ctx, store.Default(), appRegistry, syncer.Request{Trigger: syncer.Auto})
	if err == nil && !res.Ran {
		return
	}
	if err := reportSync(os.Stdout, res, err, false); err != nil {
		fmt.Fprintf(os.Stderr, "swrm: %s@%s is saved, but: %v\n", v.CLI, v.Name, err)
	}
}

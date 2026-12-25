// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/install"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/variant"
)

// clisScreen is every CLI with the profiles it can start as: who is signed in,
// how much of the plan is used, and whatever can be done about it. The first
// frame comes from the caches; the CLIs are asked after it.
type clisScreen struct {
	t        *Theme
	list     profileList
	spin     spinner.Model
	registry adapter.Registry
	bg       *bgSync
	workDir  string // cwd at construction; Update never stats it
	home     string
	now      func() time.Time
	shell    func(string) *exec.Cmd
	width    int

	// gen numbers the latest load, so answers to an older one are dropped;
	// stop ends the probes it started and pending counts those still out.
	gen     int
	stop    context.CancelFunc
	loading bool
	pending int
	// busy says what is running that must not be started twice.
	busy      string
	err, note string

	form *profileForm
	// inFlight is the submitted form, reopened if its save fails.
	inFlight *profileForm
	submits  int
	ask      *question
	// next is selected once the next load lands.
	next string
	// signing is the profile whose fresh login is announced when it is known.
	signing string
	// updated is the CLI whose version before an install or update is compared
	// with the next load's.
	updated *cliRecipeMsg
	// models is each target's default model and effort, read by load.
	models map[string]string

	keyUp, keyDown, keyDefault, keyOpen        key.Binding
	keyNew, keyEdit, keyRename, keyCopy        key.Binding
	keyRemove, keyLogin, keyUpdate, keyInstall key.Binding
	keyBind, keyFailover, keyRefresh           key.Binding
}

func newCLIsScreen(t *Theme) *clisScreen {
	wd, _ := os.Getwd()
	home, _ := config.UserHome()
	bind := func(help string, keys ...string) key.Binding {
		return key.NewBinding(key.WithKeys(keys...), key.WithHelp(keys[0], help))
	}
	return &clisScreen{
		t: t, spin: newSpinner(t), workDir: wd, home: home, now: time.Now,
		shell:       func(c string) *exec.Cmd { return install.ShellCmd(context.Background(), c) },
		keyUp:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "move")),
		keyDown:     key.NewBinding(key.WithKeys("down", "j")),
		keyDefault:  bind("make default", "enter"),
		keyInstall:  bind("install", "enter"),
		keyOpen:     bind("open here", "o"),
		keyNew:      bind("new profile", "n"),
		keyEdit:     bind("edit", "e"),
		keyRename:   bind("rename", "R"),
		keyCopy:     bind("copy", "c"),
		keyRemove:   bind("remove", "d"),
		keyLogin:    bind("sign in", "L"),
		keyUpdate:   bind("install/update the CLI", "u"),
		keyBind:     bind("use in this folder", "b"),
		keyFailover: bind("failover", "f"),
		keyRefresh:  bind("refresh", "r"),
	}
}

// Capturing covers the questions too: y, n and a must not reach the root.
func (s *clisScreen) Capturing() bool { return s.form != nil || s.ask != nil }

func (s *clisScreen) Keys() []key.Binding {
	switch {
	case s.form != nil:
		return formKeys()
	case s.ask != nil:
		return s.ask.keys()
	}
	c, p := s.list.selected()
	switch {
	case c == nil:
		return []key.Binding{s.keyRefresh}
	case p == nil:
		return []key.Binding{s.keyInstall, s.keyNew, s.keyRefresh}
	case p.Login.SignedOut():
		return []key.Binding{s.keyLogin, s.keyDefault, s.keyNew, s.keyEdit, s.keyRefresh}
	case p.IsStandard:
		return []key.Binding{s.keyDefault, s.keyOpen, s.keyNew, s.keyBind, s.keyRefresh}
	}
	return []key.Binding{s.keyDefault, s.keyOpen, s.keyNew, s.keyEdit, s.keyBind, s.keyRefresh}
}

// helpKeys is every key the screen has, whatever is selected.
func (s *clisScreen) helpKeys() []key.Binding {
	return []key.Binding{
		s.keyUp, s.keyDefault, s.keyOpen, s.keyNew, s.keyEdit, s.keyRename, s.keyCopy, s.keyRemove,
		s.keyLogin, s.keyUpdate, s.keyBind, s.keyFailover, s.keyRefresh,
	}
}

func (s *clisScreen) Status() string {
	switch {
	case s.busy != "":
		return s.spin.View() + s.t.Dim.Render(" "+s.busy)
	case s.loading || s.pending > 0:
		return s.spin.View() + s.t.Dim.Render(" asking the CLIs who is signed in…")
	case s.note != "":
		return s.t.Dim.Render(s.note)
	}
	profiles := 0
	for _, r := range s.list.rows {
		if r.profile >= 0 {
			profiles++
		}
	}
	return s.t.Dim.Render(fmt.Sprintf("%s · %s", plural(s.installed(), "CLI"), plural(profiles, "profile")))
}

// installed counts the CLIs found on this machine.
func (s *clisScreen) installed() int {
	n := 0
	for _, c := range s.list.clis {
		if c.Detection.Installed {
			n++
		}
	}
	return n
}

func (s *clisScreen) Init() tea.Cmd { return s.load(probe{logins: true}, nil) }

func (s *clisScreen) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width = msg.Width
		if s.form != nil {
			s.form.setWidth(s.width)
		}
		return nil

	case tea.MouseMsg:
		if !s.Capturing() {
			s.list.move(wheelStep(msg))
		}
		return nil

	case spinner.TickMsg:
		if !s.loading && s.pending == 0 && s.busy == "" {
			return nil
		}
		var cmd tea.Cmd
		s.spin, cmd = s.spin.Update(msg)
		return cmd

	case clisLoadedMsg:
		if msg.gen != s.gen {
			return nil
		}
		s.loading = false
		if msg.err != nil {
			s.err = msg.err.Error()
			return nil
		}
		s.list.set(msg.clis)
		s.models = msg.models
		if s.next != "" && s.list.selectTarget(s.next) {
			s.next = ""
		}
		if u := s.updated; u != nil {
			s.updated = nil
			if i := slices.IndexFunc(msg.clis, func(c account.CLIStatus) bool { return c.ID == u.cli }); i >= 0 {
				s.note = u.cli + ": " + install.VersionChange(u.before, msg.clis[i].Detection)
			}
		}
		return s.probes(msg.ask)

	case cliLoginMsg:
		if msg.gen != s.gen {
			return nil
		}
		s.pending--
		delete(s.list.asking, msg.target)
		if p := s.list.find(msg.target); p != nil {
			p.SetLogin(msg.login, msg.err)
			account.MarkTwins(s.list.clis)
			if msg.target == s.signing {
				s.signing = ""
				s.announceLogin(*p)
			}
		}
		return nil

	case cliUsageMsg:
		if msg.gen != s.gen {
			return nil
		}
		s.pending--
		if p := s.list.find(msg.target); p != nil {
			p.Usage = msg.usage
		}
		return nil

	case variantSwitchedMsg:
		if msg.err == nil {
			s.list.setDefault(msg.cli, msg.name)
		}
		if msg.picker || s.busy == "" {
			return nil // the picker in sessions reports its own
		}
		s.busy, s.note = "", msg.note
		if msg.err != nil {
			s.err = msg.err.Error()
		}
		return nil

	case cliOpenFailedMsg:
		if s.busy != "" {
			s.busy, s.err = "", msg.err.Error()
		}
		return nil

	case cliChangedMsg:
		return s.applyChange(msg)

	case homeSyncedMsg:
		return s.homeSynced(msg)

	case cliRecipeMsg:
		s.busy = ""
		if msg.err != nil {
			s.err = msg.err.Error()
			return nil
		}
		if s.Capturing() {
			s.note = "press u again"
			return nil
		}
		s.askRecipe(msg)
		return nil

	case cliRanMsg:
		return s.applyRan(msg)

	case tea.KeyMsg:
		switch {
		case s.form != nil:
			return s.updateForm(msg)
		case s.ask != nil:
			do, done := s.ask.answer(msg)
			if done {
				s.ask = nil
			}
			if do != nil {
				return do()
			}
			return nil
		}
		return s.updateKey(msg)
	}
	return nil
}

func (s *clisScreen) updateKey(msg tea.KeyMsg) tea.Cmd {
	s.err, s.note = "", ""
	switch {
	case key.Matches(msg, s.keyUp):
		s.list.move(-1)
		return nil
	case key.Matches(msg, s.keyDown):
		s.list.move(1)
		return nil
	case key.Matches(msg, s.keyRefresh):
		return s.load(probe{logins: true, usage: true}, nil)
	}
	c, p := s.list.selected()
	if c == nil || s.busy != "" {
		return nil
	}
	switch {
	case key.Matches(msg, s.keyNew):
		s.askKind(c.ID)
		return nil
	case key.Matches(msg, s.keyUpdate), p == nil && key.Matches(msg, s.keyInstall):
		return s.recipe(*c)
	case p == nil:
		return nil
	case key.Matches(msg, s.keyDefault):
		if p.Default {
			s.note = p.Target() + " is already the default"
			return nil
		}
		cli, name := p.CLI, p.Name
		return s.run("switching "+cli+" to @"+name+"…", func() tea.Msg { return switchVariant(cli, name, false) })
	case key.Matches(msg, s.keyOpen):
		return s.open(p.Variant)
	case key.Matches(msg, s.keyLogin):
		return s.login(p.Variant)
	case key.Matches(msg, s.keyBind):
		v, dir, shown := p.Variant, s.workDir, tildePath(s.workDir, s.home)
		return s.run("saving…", func() tea.Msg { return toggleBinding(v, dir, shown) })
	}
	return s.updateProfileKey(msg, p)
}

// run starts one thing that is not to be started twice.
func (s *clisScreen) run(what string, cmd tea.Cmd) tea.Cmd {
	s.busy = what
	return tea.Batch(s.spin.Tick, s.bg.track(cmd))
}

// open hands the terminal to the CLI, started as exactly this profile here.
func (s *clisScreen) open(v variant.Variant) tea.Cmd {
	a, ok := s.registry.ByID(v.CLI)
	if !ok {
		return nil
	}
	dir := s.workDir
	return s.run("starting "+v.Target()+"…", func() tea.Msg {
		spec, err := a.LaunchCommand(dir, nil)
		if err != nil {
			return cliOpenFailedMsg{err: fmt.Errorf("%s: %w", v.Target(), err)}
		}
		env, err := profileEnv(v.CLI, v.Name)
		if err != nil {
			return cliOpenFailedMsg{err: fmt.Errorf("%s: %w", v.Target(), err)}
		}
		return resumeMsg{cli: v.CLI, env: env, spec: spec}
	})
}

// cliOpenFailedMsg reports o failing to start a profile; resumeFailedMsg is Sessions' own.
type cliOpenFailedMsg struct{ err error }

// profileEnv is the environment cli@name starts in, as it is saved now: the
// list may predate an edit or a removal.
func profileEnv(cli, name string) ([]string, error) {
	vs, err := variant.Load()
	if err != nil {
		return nil, err
	}
	v, ok := vs.Find(cli, name)
	if !ok {
		return nil, fmt.Errorf("no profile %s@%s", cli, name)
	}
	return launch.Env(os.Environ(), v, nil)
}

// cliRanMsg ends something that had the terminal: a login, or with cli set an
// install or update.
type cliRanMsg struct {
	login  *variant.Variant
	recipe *cliRecipeMsg
	err    error
}

// login hands the terminal to the CLI's own login flow in v's environment.
func (s *clisScreen) login(v variant.Variant) tea.Cmd {
	a, ok := s.registry.ByID(v.CLI)
	if !ok {
		return nil
	}
	return s.run("signing in to "+v.Target()+"…", func() tea.Msg {
		c, err := account.LoginCmd(a, &v)
		if err != nil {
			return cliRanMsg{err: err}
		}
		return tea.Exec(&heldCmd{Cmd: c, head: "signing in to " + v.Target()}, func(err error) tea.Msg {
			return cliRanMsg{login: &v, err: err}
		})()
	})
}

func (s *clisScreen) announceLogin(p account.Status) {
	switch {
	case p.Unknown != "":
		s.note = p.Unknown
	case p.Login.SignedOut():
		s.err = p.Target() + " is still signed out"
	default:
		s.note = p.Target() + " is signed in: " + onOneLine(p.Who())
	}
}

// applyRan reads the state anew even after a failure: the CLI may have got
// part of the way.
func (s *clisScreen) applyRan(msg cliRanMsg) tea.Cmd {
	s.busy = ""
	if msg.login == nil && msg.recipe == nil {
		s.err = msg.err.Error()
		return nil
	}
	if msg.recipe != nil {
		if msg.err != nil {
			s.err = fmt.Sprintf("%s: %v", msg.recipe.cli, msg.err)
		} else {
			s.updated = msg.recipe
		}
		return s.load(probe{}, nil)
	}
	if msg.err != nil {
		s.err = fmt.Sprintf("%s login: %v", msg.login.CLI, msg.err)
	} else {
		s.signing = msg.login.Target()
	}
	return s.load(probe{}, msg.login)
}

// cliRecipeMsg is the vendor's command that installs or updates a CLI, and the
// version found before it ran.
type cliRecipeMsg struct {
	cli, cmd, docs string
	update         bool
	before         adapter.Detection
	err            error
}

// recipe looks the vendor's command up; nothing runs before the user says so.
func (s *clisScreen) recipe(c account.CLIStatus) tea.Cmd {
	a, ok := s.registry.ByID(c.ID)
	if !ok {
		return nil
	}
	return s.run("looking up the recipe…", func() tea.Msg {
		cmd, docs, err := install.Recipe(a, c.Detection.Installed)
		return cliRecipeMsg{cli: c.ID, cmd: cmd, docs: docs, update: c.Detection.Installed, before: c.Detection, err: err}
	})
}

func (s *clisScreen) askRecipe(r cliRecipeMsg) {
	verb := "install"
	if r.update {
		verb = "update"
	}
	s.ask = yesNo(verb+" "+r.cli+" with its vendor's own command?", func() tea.Cmd {
		return s.run(verb+" "+r.cli+"…", func() tea.Msg {
			return tea.Exec(&heldCmd{Cmd: s.shell(r.cmd), head: r.cmd},
				func(err error) tea.Msg { return cliRanMsg{recipe: &r, err: err} })()
		})
	}, r.cmd, "docs: "+r.docs)
}

// heldCmd gives the terminal to a vendor's command and, when it fails, waits
// for enter: swrm's screen would otherwise come back over the reason.
type heldCmd struct {
	*exec.Cmd
	head string
}

func (c *heldCmd) SetStdin(r io.Reader)  { c.Stdin = r }
func (c *heldCmd) SetStdout(w io.Writer) { c.Stdout = w }
func (c *heldCmd) SetStderr(w io.Writer) { c.Stderr = w }

func (c *heldCmd) Run() error {
	_, _ = fmt.Fprintf(c.Stdout, "swrm: %s\n\n", c.head)
	err := c.Cmd.Run()
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		_, _ = fmt.Fprintf(c.Stdout, "\n%v\n", err)
	}
	_, _ = fmt.Fprintf(c.Stdout, "\nit ended with %v — press enter to go back to swrm ", err)
	b := make([]byte, 1)
	for {
		// The child may have left the terminal raw, where enter is \r.
		if n, rerr := c.Stdin.Read(b); rerr != nil || n == 1 && (b[0] == '\n' || b[0] == '\r') {
			return err
		}
	}
}

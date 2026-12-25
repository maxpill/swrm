// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/muesli/termenv"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/adapter/cursor"
	"github.com/maxpill/swrm/internal/adapter/opencode"
	"github.com/maxpill/swrm/internal/variant"
)

// fixtureCLIs covers what a row can be: signed in, signed out, sharing an
// account, a provider with and without its key, unknown and not installed.
func fixtureCLIs() []account.CLIStatus {
	now := fixtureTime
	login := func(who, org, plan string) account.Login {
		return account.Login{Auth: adapter.Auth{SignedIn: true, Account: who, Org: org, OrgID: org, Plan: plan}, CheckedAt: now}
	}
	week := func(pct int, read time.Duration) account.Usage {
		return account.Usage{CheckedAt: now, AsOf: now.Add(-read), Windows: []account.Window{
			{Name: "session", Pct: pct / 4, ResetsAt: now.Add(2 * time.Hour)},
			{Name: "week", Pct: pct, ResetsAt: now.Add(23 * time.Hour)},
		}}
	}
	home := func(cli, name string) string { return "/Users/test/.config/swrm/accounts/" + cli + "/" + name }
	prof := func(v variant.Variant, l account.Login, u account.Usage) account.Status {
		v.IsStandard = v.Name == "standard"
		return account.Status{Variant: v, Login: l, Usage: u}
	}
	here := prof(variant.Variant{CLI: "claude", Name: "work", Home: home("claude", "work"), Description: "the day job", Failover: []string{"spare"}},
		login("ana@acme.example", "Acme", "team"), week(64, 0))
	here.Here, here.Bound = true, []string{"/Users/test/acme/api", "/Users/test/acme/web"}
	broken := prof(variant.Variant{CLI: "claude", Name: "glm", Env: []string{"ANTHROPIC_BASE_URL=https://api.z.example/v1", "ANTHROPIC_AUTH_TOKEN=$GLM_KEY"}}, account.Login{}, account.Usage{})
	broken.Broken = "ANTHROPIC_AUTH_TOKEN references $GLM_KEY, which is not set in shell"
	unknown := prof(variant.Variant{CLI: "opencode", Name: "standard", Default: true}, account.Login{}, account.Usage{})
	unknown.Unknown = "opencode did not answer in time"
	clis := []account.CLIStatus{
		{ID: "claude", Detection: adapter.Detection{Installed: true, Version: "2.1.347 (Claude Code)", BinaryPath: "/Users/test/.local/bin/claude", ConfigHome: "/Users/test/.claude"}, Profiles: []account.Status{
			prof(variant.Variant{CLI: "claude", Name: "standard", Default: true}, login("ana@home.example", "ana@home.example's Organization", "max 5x"), week(12, 0)),
			here,
			prof(variant.Variant{CLI: "claude", Name: "spare", Home: home("claude", "spare")}, account.Login{CheckedAt: now}, account.Usage{}),
			prof(variant.Variant{CLI: "claude", Name: "qwen", Env: []string{"ANTHROPIC_BASE_URL=https://token-plan.qwen.example/v1", "ANTHROPIC_AUTH_TOKEN=$QWEN_KEY"}}, account.Login{}, account.Usage{}),
			broken,
		}},
		{ID: "codex", Detection: adapter.Detection{Installed: true, Version: "codex-cli 0.179.0", BinaryPath: "/opt/homebrew/bin/codex", ConfigHome: "/Users/test/.codex"}, Profiles: []account.Status{
			prof(variant.Variant{CLI: "codex", Name: "standard"}, login("ana@home.example", "", "prolite"), week(92, 2*time.Hour)),
			prof(variant.Variant{CLI: "codex", Name: "second", Default: true, Home: home("codex", "second")}, login("ana@home.example", "", "prolite"), account.Usage{}),
		}},
		{ID: "opencode", Detection: adapter.Detection{Installed: true, Version: "opencode v2.5.1"}, Profiles: []account.Status{unknown}},
		{ID: "cursor", Profiles: []account.Status{prof(variant.Variant{CLI: "cursor", Name: "standard", Default: true}, account.Login{}, account.Usage{})}},
	}
	account.MarkTwins(clis)
	return clis
}

func fixtureScreen(t *testing.T, width int) *clisScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newCLIsScreen(NewTheme())
	s.now = func() time.Time { return fixtureTime }
	s.home, s.workDir, s.width = "/Users/test", "/Users/test/acme/api", width
	s.registry = allAdapters(t)
	s.list.set(fixtureCLIs())
	s.models = map[string]string{"claude": "sonnet, effort high", "claude@work": "opus, effort xhigh", "codex@second": "gpt-6.3-astra"}
	return s
}

func allAdapters(t *testing.T) adapter.Registry {
	t.Helper()
	dir := t.TempDir()
	reg, err := adapter.NewRegistry(&claude.Adapter{Home: dir}, &codex.Adapter{Home: dir},
		&opencode.Adapter{}, &antigravity.Adapter{Home: dir}, &cursor.Adapter{})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// fixtureManage is Manage open on its clis tab over the fixture list.
func fixtureManage(t *testing.T, width int) *manageScreen {
	t.Helper()
	m := newManageScreen(NewTheme())
	m.clis = fixtureScreen(t, width)
	return m
}

func TestGoldenCLIs(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		width        int
	}{
		{"Narrow", "claude@work", narrowWidth},
		{"Wide", "claude@work", wideWidth},
		{"Full", "codex@second", userWidth},
		{"Ultra", "claude@glm", ultraWidth},
		{"NotInstalled", "cursor", wideWidth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixtureManage(t, tc.width)
			if !m.clis.list.selectTarget(tc.target) {
				t.Fatalf("%s is not in the list", tc.target)
			}
			golden.RequireEqual(t, []byte(m.View(frameOf(tc.width))))
		})
	}
}

func TestGoldenCLIsQuestions(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	s.Update(keyMsg("n"))
	kind := s.View(frameOf(wideWidth))
	s.Update(keyMsg("esc"))
	s.Update(cliRecipeMsg{cli: "codex", cmd: "brew upgrade --cask codex", docs: "https://example.com/codex", update: true})
	recipe := s.View(frameOf(wideWidth))
	s.Update(keyMsg("n"))
	s.list.selectTarget("claude@work")
	s.Update(keyMsg("e"))
	golden.RequireEqual(t, []byte(strings.Join([]string{kind, recipe, s.View(frameOf(wideWidth))}, "\n\n────\n\n")))
}

// In colour, an empty styled value must not draw a blank row; goldens carry no colour.
func TestCLIsDetailHasNoBlankRowsInColour(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	s := fixtureScreen(t, wideWidth)
	s.list.selectTarget("claude@work")
	account := slices.IndexFunc(s.detail(s.t, 60, true), func(l string) bool { return strings.Contains(l, "account") })
	if next := ansi.Strip(s.detail(s.t, 60, true)[account+1]); !strings.HasPrefix(next, "org") {
		t.Errorf("after the account comes %q, want the organization", next)
	}
}

// A provider's long host must not push the plan name off the row.
func TestProfileListKeepsThePlanBesideALongName(t *testing.T) {
	p := newAccountPickerState(fixtureCLIs())
	p.list.clis[0].Profiles[0].Login.Org, p.list.clis[0].Profiles[3].Env = "", []string{"ANTHROPIC_BASE_URL=https://" + strings.Repeat("long.", 12) + "example"}
	if c := p.list.columns(80, fixtureTime); c.plan == 0 || c.who < emailWidth {
		t.Errorf("columns = %+v", c)
	}
}

func TestGoldenAccountPicker(t *testing.T) {
	p := newAccountPickerState(fixtureCLIs())
	golden.RequireEqual(t, []byte(p.View(NewTheme(), narrowWidth, testHeight-chromeHeight-2, fixtureTime)))
}

// Whatever is selected or asked, the screen fits its frame and no line is cut
// by the terminal.
func TestCLIsFitTheFrame(t *testing.T) {
	for _, width := range []int{60, narrowWidth, 100, wideWidth, userWidth} {
		for _, height := range []int{12, 16, testHeight, 50} {
			s := fixtureScreen(t, width)
			for i := range s.list.rows {
				if !s.list.selectable(i) {
					continue
				}
				s.list.cursor = i
				for _, set := range []func(){func() {}, func() { s.askKind("claude") }, func() { s.ask, s.err = nil, strings.Repeat("a long reason ", 20) }} {
					s.err, s.ask = "", nil
					set()
					f := Frame{Width: width, Height: height - chromeHeight, T: s.t}
					out := ansi.Strip(s.View(f))
					if n := strings.Count(out, "\n") + 1; n > f.Height {
						t.Fatalf("%dx%d %s: %d lines for %d", width, height, s.list.target(), n, f.Height)
					}
					if !strings.Contains(out, "❯ ") {
						t.Fatalf("%dx%d %s: the cursor is off the screen:\n%s", width, height, s.list.target(), out)
					}
					for _, l := range strings.Split(out, "\n") {
						if w := ansi.StringWidth(l); w > width {
							t.Fatalf("%dx%d %s: %d cells: %q", width, height, s.list.target(), w, l)
						}
					}
				}
			}
		}
	}
}

func TestCLIsCursorSkipsHeadingsAndFollowsTheProfile(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	var seen []string
	for range 20 {
		if at := s.list.target(); len(seen) == 0 || seen[len(seen)-1] != at {
			seen = append(seen, at)
		}
		s.Update(keyMsg("j"))
	}
	want := []string{"claude@standard", "claude@work", "claude@spare", "claude@qwen", "claude@glm",
		"codex@standard", "codex@second", "opencode@standard", "cursor"}
	if !slices.Equal(seen, want) {
		t.Errorf("down visits %v, want %v", seen, want)
	}

	s.list.selectTarget("codex@second")
	clis := fixtureCLIs()
	clis[0].Profiles = clis[0].Profiles[:2]
	s.gen = 1
	s.Update(clisLoadedMsg{gen: 1, clis: clis})
	if got := s.list.target(); got != "codex@second" {
		t.Errorf("a reload moved the cursor to %s", got)
	}
}

// An answer to a load that a newer one replaced says nothing about now.
func TestCLIsDropAnswersToAnOlderLoad(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	s.gen, s.pending = 2, 2
	stale := account.Login{Auth: adapter.Auth{SignedIn: true, Account: "old@x.example"}, CheckedAt: fixtureTime}
	s.Update(cliLoginMsg{gen: 1, target: "claude@work", login: stale})
	s.Update(cliUsageMsg{gen: 1, target: "claude@work", usage: account.Usage{}})
	s.Update(clisLoadedMsg{gen: 1})
	if p := s.list.find("claude@work"); p == nil || p.Login.Account != "ana@acme.example" || !p.Usage.Known() || s.pending != 2 {
		t.Errorf("a stale answer landed: %+v, %d pending", p, s.pending)
	}
	s.Update(cliLoginMsg{gen: 2, target: "claude@work", login: account.Login{CheckedAt: fixtureTime}})
	if p := s.list.find("claude@work"); !p.Login.SignedOut() || s.pending != 1 {
		t.Errorf("the current answer did not land: %+v", p.Login)
	}
}

func TestCLIsCaptureKeysWhileAFormOrQuestionIsOpen(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	if s.Capturing() {
		t.Fatal("an idle list captures keys")
	}
	s.Update(keyMsg("n"))
	if !s.Capturing() {
		t.Fatal("the question does not capture keys, so the root takes 'q'")
	}
	s.Update(keyMsg("a"))
	if s.form == nil || !s.Capturing() {
		t.Fatal("the form did not open or does not capture keys")
	}
	for _, k := range []string{"q", "5"} {
		s.Update(keyMsg(k))
	}
	if got := s.form.Value(0); got != "q5" {
		t.Errorf("typed %q into the name", got)
	}
	s.Update(keyMsg("esc"))
	if s.Capturing() {
		t.Error("esc left the keyboard captured")
	}
}

func TestCLIsFootersStayShort(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	for i := range s.list.rows {
		s.list.cursor = i
		if n := len(s.Keys()); n > manageHints {
			t.Errorf("%s: %d keys", s.list.target(), n)
		}
	}
}

// standard is the CLI's own login: there is nothing of swrm's to change.
func TestCLIsLeaveStandardAlone(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	for _, k := range []string{"e", "R", "d", "f"} {
		s.list.selectTarget("claude@standard")
		s.Update(keyMsg(k))
		if s.Capturing() || s.note == "" {
			t.Errorf("%s on standard: capturing %v, note %q", k, s.Capturing(), s.note)
		}
	}
	s.list.selectTarget("opencode@standard")
	s.Update(keyMsg("f"))
	if s.form != nil || !strings.Contains(s.note, "does not say when a plan is used up") {
		t.Errorf("failover for a CLI without a readable plan: note %q", s.note)
	}
}

// liveCLIs is the screen over a stub claude that keeps its login in a file of
// its config home, as the real one does.
func liveCLIs(t *testing.T) *clisScreen {
	t.Helper()
	home := hermeticHome(t)
	bin := t.TempDir()
	script := `#!/bin/sh
who="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/who"
case "$*" in
--version) echo "2.1.347 (Claude Code)" ;;
"auth login") echo "new@x.example" > "$who" ;;
"auth status --json")
  if [ -f "$who" ]; then printf '{"loggedIn":true,"email":"%s","subscriptionType":"max"}' "$(cat "$who")"; exit 0; fi
  echo '{"loggedIn":false}'; exit 1 ;;
*) echo "Current week (all models): 12% used" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := newCLIsScreen(NewTheme())
	s.workDir = t.TempDir()
	reg, err := adapter.NewRegistry(&claude.Adapter{Home: filepath.Join(home, ".claude")})
	if err != nil {
		t.Fatal(err)
	}
	s.registry = reg
	settle(t, s, s.Init())
	return s
}

// settle runs a command and everything that follows from it, as the runtime
// would, and returns the messages that went past. A login or recipe that wants
// the terminal is run in place.
func settle(t *testing.T, s *clisScreen, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	var seen []tea.Msg
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		msg := next()
		if cmds, ok := cmdList(msg); ok {
			queue = append(queue, cmds...)
			continue
		}
		switch msg.(type) {
		case nil:
			continue
		case resumeMsg:
			return append(seen, msg)
		}
		if strings.HasSuffix(strings.ToLower(typeName(msg)), "tickmsg") || strings.Contains(typeName(msg), "link") {
			continue
		}
		if run, fn, ok := execParts(msg); ok {
			msg = fn(run.Run())
		}
		seen = append(seen, msg)
		follow := s.Update(msg)
		queue = append(queue, follow)
	}
	return seen
}

func typeName(msg tea.Msg) string { return fmt.Sprintf("%T", msg) }

// execParts opens bubbletea's unexported exec message.
func execParts(msg tea.Msg) (tea.ExecCommand, tea.ExecCallback, bool) {
	if typeName(msg) != "tea.execMsg" {
		return nil, nil, false
	}
	v := reflect.New(reflect.TypeOf(msg)).Elem()
	v.Set(reflect.ValueOf(msg))
	field := func(i int) any {
		return reflect.NewAt(v.Field(i).Type(), v.Field(i).Addr().UnsafePointer()).Elem().Interface()
	}
	run := field(0).(tea.ExecCommand)
	run.SetStdin(strings.NewReader("\n"))
	run.SetStdout(io.Discard)
	run.SetStderr(io.Discard)
	return run, field(1).(tea.ExecCallback), true
}

func press1(t *testing.T, s *clisScreen, keys ...string) []tea.Msg {
	t.Helper()
	var seen []tea.Msg
	for _, k := range keys {
		cmd := s.Update(keyMsg(k))
		seen = append(seen, settle(t, s, cmd)...)
	}
	return seen
}

func typed(s *clisScreen, field int, value string) {
	s.form.fields[field].input.SetValue(value)
}

// The whole life of an account, driven by keys alone.
func TestCLIsLifeOfAnAccount(t *testing.T) {
	s := liveCLIs(t)
	if p := s.list.find("claude@standard"); p == nil || !p.Login.SignedOut() {
		t.Fatalf("standard = %+v, want signed out", p)
	}

	press1(t, s, "n", "a")
	typed(s, 0, "work")
	press1(t, s, "ctrl+s")
	if s.list.target() != "claude@work" || s.ask == nil || !strings.Contains(s.ask.title, "sign in to claude@work now") {
		t.Fatalf("after adding: selected %s, ask %+v, err %q", s.list.target(), s.ask, s.err)
	}
	press1(t, s, "y")
	if p := s.list.find("claude@work"); p.Login.Account != "new@x.example" || !strings.Contains(s.note, "is signed in: new@x.example") {
		t.Fatalf("after the login: %+v, note %q, err %q", p.Login, s.note, s.err)
	}
	if p := s.list.find("claude@standard"); !p.Login.SignedOut() {
		t.Error("the login landed in standard's home too")
	}

	press1(t, s, "enter")
	if p := s.list.find("claude@work"); !p.Default {
		t.Errorf("enter did not make it the default, err %q", s.err)
	}
	press1(t, s, "b")
	if p := s.list.find("claude@work"); !p.Here || len(p.Bound) != 1 {
		t.Errorf("b did not bind the folder: %+v, err %q", p.Bound, s.err)
	}
	press1(t, s, "b")
	if p := s.list.find("claude@work"); p.Here || len(p.Bound) != 0 {
		t.Errorf("b did not unbind the folder: %+v, err %q", p.Bound, s.err)
	}

	was := s.list.find("claude@work").Home
	press1(t, s, "R")
	typed(s, 0, "job")
	press1(t, s, "enter")
	p := s.list.find("claude@job")
	if p == nil || p.Home != was || p.Login.Account != "new@x.example" || s.list.target() != "claude@job" {
		t.Fatalf("after the rename: %+v, selected %s, err %q", p, s.list.target(), s.err)
	}

	seen := press1(t, s, "o")
	res, ok := seen[len(seen)-1].(resumeMsg)
	if !ok || res.spec.Dir != s.workDir || !slices.Contains(res.env, "CLAUDE_CONFIG_DIR="+was) {
		t.Errorf("o gave %#v, want claude started in %s as @job", seen[len(seen)-1], s.workDir)
	}
	s.busy = ""

	press1(t, s, "d")
	if s.ask == nil || !strings.Contains(s.ask.title, "remove claude@job") {
		t.Fatalf("d asks %+v", s.ask)
	}
	s.list.move(-1) // a reload can move the cursor before the answer
	press1(t, s, "y")
	if s.list.find("claude@job") != nil {
		t.Errorf("the profile is still listed, err %q", s.err)
	}
	if _, err := os.Stat(was); err != nil {
		t.Errorf("removing the profile touched its home: %v", err)
	}
}

// A preset's long env survives an edit of something else, a copy gets a home
// of its own only when its source has one, and a refused save keeps the form.
func TestCLIsFormsKeepWhatTheyShow(t *testing.T) {
	s := liveCLIs(t)
	env := []string{
		"ANTHROPIC_BASE_URL=https://dashscope.example/api/v2/apps/claude-code-proxy/with/a/rather/long/path/to/it",
		"ANTHROPIC_AUTH_TOKEN=$QWEN_API_KEY", "ANTHROPIC_MODEL=qwen3-coder-plus",
		"ANTHROPIC_SMALL_FAST_MODEL=qwen3-coder-flash", "API_TIMEOUT_MS=3000000",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_MAX_OUTPUT_TOKENS=64000",
	}
	press1(t, s, "n", "p")
	typed(s, 0, "qwen")
	typed(s, 1, strings.Join(env, ", "))
	press1(t, s, "ctrl+s")
	if s.ask != nil {
		t.Errorf("a provider was offered a login: %+v", s.ask)
	}
	press1(t, s, "e")
	typed(s, 0, "only this changed")
	press1(t, s, "ctrl+s")
	p := s.list.find("claude@qwen")
	if p == nil || p.Description != "only this changed" || !slices.Equal(p.Env, env) || p.Home != "" {
		t.Fatalf("after the edit: %+v, err %q", p, s.err)
	}
	if !strings.Contains(p.Broken, "QWEN_API_KEY") {
		t.Errorf("an unset key is not reported: %q", p.Broken)
	}

	press1(t, s, "c")
	typed(s, 0, "qwen2")
	press1(t, s, "ctrl+s")
	if c := s.list.find("claude@qwen2"); c == nil || c.Home != "" || !slices.Equal(c.Env, env) {
		t.Errorf("copy of a provider = %+v", c)
	}

	press1(t, s, "n", "a")
	typed(s, 0, "qwen")
	typed(s, 1, "typed before the clash")
	press1(t, s, "ctrl+s")
	if s.form == nil || s.form.Value(1) != "typed before the clash" || !strings.Contains(s.form.err, "already exists") {
		t.Fatalf("a refused save lost the form: form %v, err %q", s.form != nil, s.err)
	}
	typed(s, 0, "work")
	press1(t, s, "ctrl+s", "n", "c")
	typed(s, 0, "work2")
	press1(t, s, "ctrl+s")
	if c := s.list.find("claude@work2"); c == nil || c.Home != variant.DefaultHome("claude", "work2") {
		t.Errorf("copy of an account = %+v, want a home of its own", c)
	}

	press1(t, s, "n", "f")
	typed(s, 0, "qwen, nobody")
	press1(t, s, "ctrl+s")
	if s.form == nil || !strings.Contains(s.form.err, `no profile "nobody"`) {
		t.Fatal("an unknown failover name was accepted")
	}
	typed(s, 0, "work, qwen")
	press1(t, s, "ctrl+s")
	if p := s.list.find("claude@work2"); !slices.Equal(p.Failover, []string{"work", "qwen"}) {
		t.Errorf("failover = %v, err %q", p.Failover, s.err)
	}
}

// A vendor's command that fails leaves its reason on the screen until enter;
// one that works does not hold the user up.
func TestHeldCommandWaitsOnlyAfterAFailure(t *testing.T) {
	for _, tc := range []struct {
		script, in, left string
		wantErr          bool
	}{{"echo fine", "\n", "\n", false}, {"echo broken; exit 3", "x\rrest", "rest", true}} {
		// A file, as the terminal is: the child gets it rather than a copy.
		in, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.WriteString(tc.in)
		_ = w.Close()
		out := &bytes.Buffer{}
		c := &heldCmd{Cmd: exec.Command("/bin/sh", "-c", tc.script), head: "the recipe"}
		c.SetStdin(in)
		c.SetStdout(out)
		c.SetStderr(out)
		err = c.Run()
		if (err != nil) != tc.wantErr || strings.Contains(out.String(), "press enter") != tc.wantErr || !strings.Contains(out.String(), "the recipe") {
			t.Errorf("%q: err %v, output %q", tc.script, err, out)
		}
		if left, _ := io.ReadAll(in); string(left) != tc.left {
			t.Errorf("%q: %q left unread, want %q", tc.script, left, tc.left)
		}
	}
}

// What ran in the terminal is over: its version is compared, or its failure said.
func TestCLIsReportWhatAnUpdateDid(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	before := adapter.Detection{Installed: true, Version: "2.1.340 (Claude Code)"}
	s.Update(cliRanMsg{recipe: &cliRecipeMsg{cli: "claude", update: true, before: before}})
	s.Update(clisLoadedMsg{gen: s.gen, clis: fixtureCLIs()})
	if s.note != "claude: 2.1.340 → 2.1.347" {
		t.Errorf("note = %q", s.note)
	}
	s.Update(cliRanMsg{recipe: &cliRecipeMsg{cli: "claude"}, err: errors.New("exit status 1")})
	if !strings.Contains(s.err, "claude: exit status 1") {
		t.Errorf("err = %q", s.err)
	}
}

// Manage's clis tab gets the keys while it is open, except Manage's own tab
// and sync keys, and gets every result whichever tab is open.
func TestManageHandsTheCLIsTabItsKeysAndEveryResult(t *testing.T) {
	m := newTestManage(t)
	m.tab = tabCLIs
	m.clis.Update(clisLoadedMsg{gen: m.clis.gen, clis: fixtureCLIs()})
	m.Update(keyMsg("n"))
	if m.clis.ask == nil || !m.Capturing() {
		t.Fatal("n did not reach the clis tab, or its question does not capture keys")
	}
	m.Update(keyMsg("right"))
	if m.tab != tabCLIs || m.clis.ask == nil {
		t.Fatalf("→ went past the open question: tab %v", m.tab)
	}
	m.Update(keyMsg("esc"))
	m.Update(keyMsg("right"))
	if m.tab != tabSkills {
		t.Fatalf("→ stayed on %v", m.tab)
	}

	m.Update(cliRecipeMsg{cli: "codex", cmd: "brew upgrade --cask codex", update: true})
	if m.clis.ask == nil || m.Capturing() {
		t.Error("a question that came while skills was open was lost, or captures keys there")
	}
	m.Update(cliLoginMsg{gen: m.clis.gen, target: "claude@spare", login: account.Login{Auth: adapter.Auth{SignedIn: true, Account: "late@example.com"}, CheckedAt: fixtureTime}})
	if m.clis.list.find("claude@spare").Login.Account != "late@example.com" {
		t.Error("a sign-in answer that came while skills was open was lost")
	}
	m.Update(manageTabMsg{tab: tabCLIs})
	if m.tab != tabCLIs || !m.Capturing() || !strings.Contains(m.View(frameOf(wideWidth)), "update codex") {
		t.Error("the waiting question is not shown on return")
	}
}

// 3 in the @ picker opens Manage on the clis tab.
func TestPickerOpensManageOnTheCLIsTab(t *testing.T) {
	s := newSessionsScreen(NewTheme())
	s.accountPicker = newAccountPickerState(fixtureCLIs())
	cmd := s.updateAccountPicker(keyMsg("3"))
	msgs, ok := cmdList(cmd())
	if !ok || len(msgs) != 2 || s.accountPicker != nil {
		t.Fatalf("picker answered %T", cmd())
	}
	if got := msgs[0](); got != (gotoScreenMsg{id: ScreenManage}) {
		t.Errorf("first = %#v", got)
	}
	if got := msgs[1](); got != (manageTabMsg{tab: tabCLIs}) {
		t.Errorf("second = %#v", got)
	}
}

// A default switched in the @ picker shows here, and its failure is not ours.
func TestCLIsFollowThePickersSwitch(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	s.Update(variantSwitchedMsg{picker: true, cli: "claude", name: "work", note: "switched"})
	if !s.list.find("claude@work").Default || s.list.find("claude@standard").Default || s.note != "" {
		t.Errorf("the switch did not land, note %q", s.note)
	}
	s.Update(variantSwitchedMsg{err: errors.New("locked")})
	if s.err != "" {
		t.Errorf("err = %q", s.err)
	}
}

// The yes answer builds the vendor command inside the Cmd, never on Update.
func TestRecipeYesBuildsCommandOffUpdate(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	built := 0
	s.shell = func(string) *exec.Cmd { built++; return exec.Command("true") }
	s.Update(cliRecipeMsg{cli: "codex", cmd: "brew upgrade --cask codex", update: true})
	cmd := s.Update(keyMsg("y"))
	if built != 0 {
		t.Fatalf("command built on Update (%d)", built)
	}
	if cmd == nil {
		t.Fatal("no command")
	}
}

// A recipe that lands under an open question says so instead of vanishing.
func TestRecipeUnderOpenQuestionLeavesANote(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	s.Update(keyMsg("n"))
	if !s.Capturing() {
		t.Fatal("form not open")
	}
	s.busy = "looking up the recipe…"
	s.Update(cliRecipeMsg{cli: "codex", cmd: "x", update: true})
	if s.busy != "" || s.note != "press u again" {
		t.Errorf("busy %q note %q", s.busy, s.note)
	}
}

// A failed switch from the @ picker is flagged as the picker's, so a busy clis op ignores it.
func TestPickerSwitchFailureIsFlaggedPicker(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	msg, ok := s.pickerSwitchCmd("claude", "nope", false)().(variantSwitchedMsg)
	if !ok || msg.err == nil || !msg.picker {
		t.Fatalf("msg = %#v", msg)
	}
	c := fixtureScreen(t, wideWidth)
	c.busy = "signing in…"
	c.Update(msg)
	if c.busy == "" || c.err != "" {
		t.Errorf("clis took the picker's failure: busy %q err %q", c.busy, c.err)
	}
}

// The model comes with the load, the store's before the CLI's own.
func TestCLIsLoadReadsModels(t *testing.T) {
	s := fixtureScreen(t, wideWidth)
	home := t.TempDir()
	a := &claude.Adapter{Home: home}
	settings := filepath.Join(home, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"model": "opus", "effortLevel": "low"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clis := []account.CLIStatus{{ID: "claude", Detection: adapter.Detection{Installed: true}}}
	got := loadModels([]adapter.Adapter{a, &codex.Adapter{Home: home}}, clis)
	if len(got) != 1 || got["claude"] != "opus, effort low" {
		t.Fatalf("models = %v", got)
	}
	s.gen = 1
	s.Update(clisLoadedMsg{gen: 1, clis: fixtureCLIs(), models: got})
	if view := strings.Join(s.detail(s.t, 60, true), "\n"); !strings.Contains(view, "opus, effort low") {
		t.Errorf("detail:\n%s", view)
	}
}

// "none" alone turns failover off, as `swrm profile failover x none` does.
func TestFailoverNoneTurnsItOff(t *testing.T) {
	for in, want := range map[string][]string{
		"none":            nil,
		" none ":          nil,
		"":                nil,
		" work ,  qwen ":  {"work", "qwen"},
		"work none":       {"work", "none"},
		"none, work, x y": {"none", "work", "x", "y"},
	} {
		if got := splitNames(in); !slices.Equal(got, want) {
			t.Errorf("splitNames(%q) = %q, want %q", in, got, want)
		}
	}
}

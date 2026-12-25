// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// memCLI is a target that keeps seeded sessions in memory. drop makes its
// reader lose a turn, which is how a format the reader no longer understands
// shows up.
type memCLI struct {
	adapter.Adapter
	id       string
	seeded   map[string][]adapter.SeedTurn
	envs     map[string][]string
	drop     bool
	unseeded []string
}

func newMem(id string) *memCLI {
	return &memCLI{id: id, seeded: map[string][]adapter.SeedTurn{}, envs: map[string][]string{}}
}

func (m *memCLI) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: m.id, DisplayName: m.id + " CLI", Binary: m.id}
}
func (m *memCLI) InitialPromptArgs(p string) ([]string, error) { return []string{p}, nil }
func (m *memCLI) LaunchCommand(cwd string, a []string) (process.Spec, error) {
	return process.Spec{Cmd: m.id, Args: a, Dir: cwd}, nil
}
func (m *memCLI) ResumeCommand(s adapter.Session) (process.Spec, error) {
	return process.Spec{Cmd: m.id, Args: []string{"resume", s.ID}, Dir: s.Cwd}, nil
}
func (m *memCLI) AddDirArgs(d string) []string { return []string{"--add-dir=" + d} }
func (m *memCLI) SeedVerifiedThrough() string  { return "1.0" }
func (m *memCLI) Seed(_ context.Context, r adapter.SeedRequest) (adapter.Session, error) {
	id := "seeded" + string(rune('0'+len(m.seeded)))
	m.seeded[id] = r.Turns
	m.envs[id] = r.Env
	return adapter.Session{CLI: m.id, ID: id, Cwd: r.Cwd, Title: r.Title}, nil
}
func (m *memCLI) Unseed(ctx context.Context, s adapter.Session, _ []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.unseeded = append(m.unseeded, s.ID)
	delete(m.seeded, s.ID)
	return nil
}
func (m *memCLI) Messages(_ context.Context, s adapter.Session) ([]adapter.Message, error) {
	var out []adapter.Message
	for _, t := range m.seeded[s.ID] {
		sp := "Assistant"
		if t.User {
			sp = "You"
		}
		out = append(out, adapter.Message{Speaker: sp, Text: t.Text})
	}
	if m.drop && len(out) > 1 {
		out = out[:len(out)-1]
	}
	return out, nil
}

type memForker struct{ *memCLI }

func (m memForker) ForkCommand(s adapter.Session) (process.Spec, error) {
	if s.Account != "" {
		return process.Spec{}, adapter.ErrNotSupported
	}
	return process.Spec{Cmd: m.id, Args: []string{"fork", s.ID}, Dir: s.Cwd}, nil
}

func writeVariants(t *testing.T, toml string) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(os.Getenv("SWRM_HOME"), "variants.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
}

func register(t *testing.T, as ...adapter.Adapter) {
	t.Helper()
	prev := append([]adapter.Adapter(nil), adapter.All()...)
	t.Cleanup(func() { adapter.Reset(prev) })
	for _, a := range as {
		adapter.Register(a)
	}
}

func conversation() []adapter.Message {
	return []adapter.Message{
		you("fix the flaky login test"),
		{Speaker: "Claude", Text: "running it", Tools: []adapter.ToolCall{{Name: "Bash", Summary: "go test ./auth", Output: "FAIL: TestLogin (timeout)"}}},
		you("make CI green"),
		bot("CI is green now"),
	}
}

func request(t *testing.T, target string) Request {
	return Request{
		Session: adapter.Session{CLI: "claude", ID: "orig", Cwd: t.TempDir(), Title: "flaky login", Model: "claude-opus-5-5"},
		Source:  "Claude Code", Msgs: conversation(), Target: Target{CLI: target, Variant: "standard"},
		Now: time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC),
	}
}

func TestRunSeedsANativeSessionAndResumesIt(t *testing.T) {
	m := newMem("hoseed")
	register(t, m)
	req := request(t, "hoseed")
	req.Note = "now add a regression test"
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivery.Mode != ModeNative || res.Seeded == nil {
		t.Fatalf("delivery = %+v", res.Delivery)
	}
	want := []string{"resume", res.Seeded.ID, "--add-dir=" + filepath.Dir(res.DocPath), "now add a regression test"}
	if !slices.Equal(res.Spec.Args, want) || res.Spec.Dir != req.Session.Cwd {
		t.Fatalf("spec = %+v, want args %v", res.Spec, want)
	}
	turns := m.seeded[res.Seeded.ID]
	if len(turns) != 4 || !turns[0].User || turns[1].User {
		t.Fatalf("turns = %+v", turns)
	}
	if title, ok := adapter.HandoffTitle(turns[0].Text); !ok || title != "flaky login" {
		t.Errorf("seed does not open with the handoff line: %q", turns[0].Text)
	}
	if !strings.Contains(turns[1].Text, "[tool Bash] go test ./auth\n[output]\nFAIL: TestLogin (timeout)\n[/output]") {
		t.Errorf("tool activity lost: %q", turns[1].Text)
	}
	if _, err := os.Stat(res.DocPath); err != nil {
		t.Errorf("transcript file: %v", err)
	}
}

func TestRunFallsBackToThePromptWhenTheSeedDoesNotReadBack(t *testing.T) {
	m := newMem("hodrift")
	m.drop = true
	register(t, m)
	res, err := Run(context.Background(), request(t, "hodrift"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivery.Mode != ModePrompt || !strings.Contains(res.Delivery.Reason, "reads back as 3 turns, not 4") {
		t.Fatalf("delivery = %+v", res.Delivery)
	}
	if len(m.unseeded) != 1 || len(m.seeded) != 0 {
		t.Errorf("the failed seed was not removed: unseeded %v, left %v", m.unseeded, m.seeded)
	}
	if len(res.Spec.Args) != 2 || !strings.HasPrefix(res.Spec.Args[0], "--add-dir=") || !strings.Contains(res.Spec.Args[1], `<turn speaker="assistant">`) {
		t.Fatalf("prompt launch = %+v", res.Spec.Args)
	}

	req := request(t, "hodrift")
	req.Mode = ModeNative
	if _, err := Run(context.Background(), req); err == nil {
		t.Fatal("a forced native handoff fell back silently")
	}
}

func TestRunForksWithinTheSameCLIAndStandardVariant(t *testing.T) {
	writeVariants(t, `
[[variant]]
  cli = "claude"
  name = "minimax"
  env = ["ANTHROPIC_BASE_URL=https://api.minimax.io"]
`)
	m := memForker{newMem("claude")}
	register(t, m)
	req := request(t, "claude")
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivery.Mode != ModeFork || !slices.Equal(res.Spec.Args[:2], []string{"fork", "orig"}) || len(m.seeded) != 0 {
		t.Fatalf("delivery %+v spec %+v", res.Delivery, res.Spec)
	}

	req.Target = Target{CLI: "claude", Variant: "minimax", Env: []string{"ANTHROPIC_BASE_URL=https://api.minimax.io"}}
	res, err = Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivery.Mode != ModeNative {
		t.Fatalf("a preset forked instead of getting a written copy: %+v", res.Delivery)
	}
	if v, _ := adapter.EnvValue(m.envs[res.Seeded.ID], "ANTHROPIC_BASE_URL"); v != "https://api.minimax.io" {
		t.Errorf("seed did not see the preset env: %v", m.envs[res.Seeded.ID])
	}
}

// A shell can export a config home of its own. The fork has to run in the
// home that holds the session, or the CLI finds no such conversation.
func TestRunForksInTheHomeThatHoldsTheSession(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	other := filepath.Join(t.TempDir(), "claude-alt")
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	register(t, memForker{newMem("claude")})
	for _, c := range []struct {
		name, source string
		want         bool
	}{
		{"in the default home", filepath.Join(t.TempDir(), ".claude", "projects", "p", "orig.jsonl"), false},
		{"in the exported home", filepath.Join(other, "projects", "p", "orig.jsonl"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := request(t, "claude")
			req.Session.SourcePath = c.source
			res, err := Run(context.Background(), req)
			if err != nil || res.Delivery.Mode != ModeFork {
				t.Fatalf("delivery %+v, %v", res.Delivery, err)
			}
			if got := slices.Contains(res.Env, "CLAUDE_CONFIG_DIR="+other); got != c.want || len(res.Env) == 0 {
				t.Errorf("CLAUDE_CONFIG_DIR exported: %v, want %v", got, c.want)
			}
		})
	}
}

// A session whose model only one home-less preset names ran on that preset;
// its fork runs there too, as a fork from the list and a resume do.
func TestRunForksOnThePresetTheSessionRanOn(t *testing.T) {
	writeVariants(t, `
[[variant]]
  cli = "claude"
  name = "minimax"
  env = ["ANTHROPIC_BASE_URL=https://api.minimax.io", "ANTHROPIC_MODEL=MiniMax-M2"]
`)
	register(t, memForker{newMem("claude")})
	req := request(t, "claude")
	req.Session.Model = "MiniMax-M2"
	res, err := Run(context.Background(), req)
	if err != nil || res.Delivery.Mode != ModeFork {
		t.Fatalf("delivery %+v, %v", res.Delivery, err)
	}
	if v, _ := adapter.EnvValue(res.Env, "ANTHROPIC_BASE_URL"); v != "https://api.minimax.io" {
		t.Errorf("the fork left the session's provider: ANTHROPIC_BASE_URL=%q", v)
	}
}

// cancelCLI has its handoff cancelled while one step runs.
type cancelCLI struct {
	*memCLI
	at     string
	cancel context.CancelFunc
}

func (c cancelCLI) Messages(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	if c.at == "verify" {
		c.cancel()
		return nil, ctx.Err()
	}
	return c.memCLI.Messages(ctx, s)
}

func (c cancelCLI) ResumeCommand(adapter.Session) (process.Spec, error) {
	c.cancel()
	return process.Spec{}, context.Canceled
}

func TestACancelledHandoffLeavesNoSession(t *testing.T) {
	for _, at := range []string{"verify", "launch"} {
		t.Run(at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m := newMem("hocancel")
			register(t, cancelCLI{m, at, cancel})
			req := request(t, "hocancel")
			req.Mode = ModeNative
			if _, err := Run(ctx, req); err == nil {
				t.Fatal("a cancelled handoff succeeded")
			}
			if len(m.envs) != 1 || len(m.seeded) != 0 {
				t.Errorf("%d written, %d left behind", len(m.envs), len(m.seeded))
			}
		})
	}
}

func TestRunPromptsATargetThatCannotHoldASession(t *testing.T) {
	register(t, plainCLI{newMem("hoprompt")})
	res, err := Run(context.Background(), request(t, "hoprompt"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivery.Mode != ModePrompt || !strings.Contains(res.Delivery.Reason, "cannot be written") {
		t.Fatalf("delivery = %+v", res.Delivery)
	}
	p := res.Spec.Args[len(res.Spec.Args)-1]
	for _, want := range []string{"Handoff from Claude Code: flaky login", "inside <turn> tags", "make CI green", "then wait for my next message"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

// plainCLI hides the seeding methods of memCLI.
type plainCLI struct{ m *memCLI }

func (p plainCLI) Info() adapter.CLIInfo                        { return p.m.Info() }
func (p plainCLI) InitialPromptArgs(s string) ([]string, error) { return p.m.InitialPromptArgs(s) }
func (p plainCLI) LaunchCommand(cwd string, a []string) (process.Spec, error) {
	return p.m.LaunchCommand(cwd, a)
}
func (p plainCLI) Capabilities() adapter.Capabilities                { return adapter.Capabilities{} }
func (p plainCLI) Detect(context.Context) (adapter.Detection, error) { return adapter.Detection{}, nil }
func (p plainCLI) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	return nil, adapter.ErrNotSupported
}
func (p plainCLI) Preview(context.Context, adapter.Session, int) (string, error) { return "", nil }
func (p plainCLI) Transcript(context.Context, adapter.Session) (string, error)   { return "", nil }
func (p plainCLI) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}
func (p plainCLI) ResumeCommand(adapter.Session) (process.Spec, error) { return process.Spec{}, nil }
func (p plainCLI) ResumeLatestCommand(string) (process.Spec, error)    { return process.Spec{}, nil }
func (p plainCLI) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}
func (p plainCLI) Delete(context.Context, adapter.Session) error { return adapter.ErrNotSupported }
func (p plainCLI) SessionFiles(adapter.Session) []string         { return nil }
func (p plainCLI) ConfigTargets() adapter.ConfigTargets          { return adapter.ConfigTargets{} }
func (p plainCLI) Descriptor() adapter.Descriptor                { return adapter.Descriptor{} }
func (p plainCLI) AddDirArgs(d string) []string                  { return p.m.AddDirArgs(d) }

func TestRunChecksTheProjectFolderFirst(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	register(t, newMem("hogone"))
	req := request(t, "hogone")
	req.Session.Cwd = filepath.Join(req.Session.Cwd, "gone")
	if _, err := Run(context.Background(), req); err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(Dir()); len(entries) != 0 {
		t.Errorf("a failed handoff left %d files behind", len(entries))
	}
}

func TestRunPlainTargetFollowsTheDefaultVariant(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(os.Getenv("SWRM_HOME"), "variants.toml"), []byte(`
[[variant]]
  cli = "hovar"
  name = "alt"
  default = true
  env = ["WHO=alt"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newMem("hovar")
	register(t, m)
	req := request(t, "hovar")
	req.Target = Target{CLI: "hovar"}
	res, err := Run(context.Background(), req)
	if err != nil || !slices.Contains(res.Env, "WHO=alt") {
		t.Fatalf("plain target ignored the default variant: %v", err)
	}
	req.Target.Variant = "standard"
	if res, err = Run(context.Background(), req); err != nil || res.Env == nil || slices.Contains(res.Env, "WHO=alt") {
		t.Fatalf("explicit standard: env nil %v, %v", res.Env == nil, err)
	}
}

// A standard target still gets an env, so an inherited profile home is dropped from the launch.
func TestRunStandardTargetDropsAnInheritedProfileHome(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	profile := filepath.Join(os.Getenv("SWRM_HOME"), "accounts", "claude", "work")
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	m := newMem("hostd")
	register(t, m)
	res, err := Run(context.Background(), request(t, "hostd"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Env == nil || slices.Contains(res.Env, "CLAUDE_CONFIG_DIR="+profile) {
		t.Fatalf("standard target kept the inherited profile home (env nil: %v)", res.Env == nil)
	}
}

// A picker target carries a bare variant overlay; it must still go through
// the launch precedence rules instead of a plain merge over swrm's env.
func TestRunPickerTargetGoesThroughLaunchEnv(t *testing.T) {
	writeVariants(t, `
[[variant]]
  cli = "hopick"
  name = "alt"
  env = ["WHO=alt"]
`)
	profile := filepath.Join(os.Getenv("SWRM_HOME"), "accounts", "claude", "work")
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	register(t, newMem("hopick"))
	req := request(t, "hopick")
	req.Target = Target{CLI: "hopick", Variant: "alt", Env: []string{"WHO=alt"}}
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Env, "WHO=alt") || slices.Contains(res.Env, "CLAUDE_CONFIG_DIR="+profile) {
		t.Fatalf("picker target: WHO=alt %v, profile home kept %v", slices.Contains(res.Env, "WHO=alt"), slices.Contains(res.Env, "CLAUDE_CONFIG_DIR="+profile))
	}
}

func TestPreviewOfMatchesWhatRunWouldDo(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	m := newMem("hoprev")
	register(t, m)
	req := request(t, "hoprev")
	p, err := PreviewOf(req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Delivery.Mode != ModeNative || p.Turns != 4 || p.Total != 4 || p.Outputs != 1 || p.Last != "make CI green" || p.Tokens == 0 {
		t.Fatalf("preview = %+v", p)
	}
	if !strings.HasPrefix(p.Text, "── you ──\nHandoff from Claude Code: flaky login") {
		t.Errorf("text = %.80q", p.Text)
	}
	if len(m.seeded) != 0 {
		t.Error("a preview wrote a session")
	}
	if entries, _ := os.ReadDir(Dir()); len(entries) != 0 {
		t.Error("a preview wrote a transcript")
	}
}

// A zero Now defaults to the current time, so the transcript and its file name get a real date.
func TestRunDefaultsAZeroNow(t *testing.T) {
	register(t, newMem("honow"))
	req := request(t, "honow")
	req.Now = time.Time{}
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(filepath.Base(res.DocPath), "0001") {
		t.Errorf("transcript named for year 1: %s", res.DocPath)
	}
}

func TestRunContinuesInDirWhenTheRecordedFolderIsGone(t *testing.T) {
	writeVariants(t, "")
	m := memForker{newMem("claude")}
	register(t, m)
	req := request(t, "claude")
	req.Session.Cwd = filepath.Join(req.Session.Cwd, "gone")
	if _, err := Run(context.Background(), req); err == nil {
		t.Fatal("a missing folder without Dir must fail")
	}
	req.Dir = t.TempDir()
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivery.Mode != ModeNative || res.Seeded == nil || res.Seeded.Cwd != req.Dir {
		t.Fatalf("delivery %+v seeded %+v", res.Delivery, res.Seeded)
	}
	p, err := PreviewOf(req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Delivery.Mode != ModeNative || p.Dir != req.Dir || !strings.Contains(p.Delivery.Reason, req.Dir) {
		t.Errorf("preview = %+v", p)
	}
	req.Dir = filepath.Join(req.Dir, "gone too")
	if _, err := Run(context.Background(), req); err == nil {
		t.Error("a missing Dir must fail too")
	}
}

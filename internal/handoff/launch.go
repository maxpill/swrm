// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

// Target is where a handoff continues. Env, when set, is a variant's already
// resolved environment; otherwise Variant names the variant to resolve ("" is
// whatever a direct launch of CLI would pick for the project).
type Target struct {
	CLI     string
	Variant string
	Env     []string
}

// Request is one handoff: a source conversation and where it continues.
type Request struct {
	Session adapter.Session
	Source  string // the source CLI's display name
	Msgs    []adapter.Message
	Full    bool
	Target  Target
	// Note is the user's first message to the target; with none, a resumed
	// session waits for one.
	Note string
	// Summary, when a model wrote one, replaces the deterministic account of
	// the turns left out.
	Summary   string
	SummaryBy string
	// Mode forces a delivery: ModeNative refuses to fall back, ModePrompt
	// skips writing a session. "" picks the best one.
	Mode    Mode
	Version string // the target CLI's installed version, "" when unknown
	Now     time.Time
	// Dir is where to continue when the session's recorded folder is gone
	// (the folder swrm was started from); it never overrides an existing one.
	Dir string
}

// Result is the launch a handoff prepared.
type Result struct {
	Spec     process.Spec
	Env      []string // nil inherits swrm's own
	Delivery Delivery
	Seeded   *adapter.Session // the session written for a native delivery
	DocPath  string
}

// Run writes the transcript file, picks a delivery and prepares its launch. A
// written session that fails verification is removed again and the handoff
// falls back to the prompt, with the reason on the Delivery. The project
// folder is checked first, so a missing one leaves nothing behind.
func Run(ctx context.Context, req Request) (Result, error) {
	var res Result
	if req.Now.IsZero() {
		req.Now = time.Now()
	}
	cwd, moved, err := workdir(req)
	if err != nil {
		return res, err
	}
	a, ok := adapter.ByID(req.Target.CLI)
	if !ok {
		return res, fmt.Errorf("no adapter for %s", req.Target.CLI)
	}
	env, standard, err := resolveTarget(req.Target, cwd)
	if err != nil {
		return res, err
	}
	res.Env = env

	b := NewBundle(req.Session, req.Source, req.Msgs, req.Full)
	b.Summary, b.SummaryBy = req.Summary, req.SummaryBy
	path, err := Write(req.Session, Render(req.Session, b.Source, b.All, b.Kept, b.Omitted), req.Now)
	if err != nil {
		return res, err
	}
	b.DocPath, res.DocPath = path, path

	d := planIn(req.Session, a, standard, moved)
	switch {
	case req.Mode == ModePrompt:
		d = Delivery{Mode: ModePrompt, Reason: "prompt requested"}
	case req.Mode == ModeNative && d.Mode == ModeFork:
		d = Delivery{Mode: ModeNative}
	case req.Mode == ModeNative && d.Mode == ModePrompt:
		return res, errors.New(d.Reason)
	}

	switch d.Mode {
	case ModeFork:
		spec, err := a.(adapter.Forker).ForkCommand(req.Session)
		if err != nil {
			return res, err
		}
		// The fork reads the original, so it runs in the home and on the provider that hold it.
		if res.Env, err = account.SessionEnv(req.Session); err != nil {
			return res, err
		}
		res.Spec, err = withNote(a, spec, req.Note, path)
		res.Delivery = d
		return res, err
	case ModeNative:
		s, err := seed(ctx, a, b, cwd, env, req)
		if err == nil {
			spec, rerr := a.ResumeCommand(s)
			if rerr == nil {
				res.Spec, rerr = withNote(a, spec, req.Note, path)
			}
			if rerr == nil {
				res.Delivery, res.Seeded = d, &s
				return res, nil
			}
			unseed(ctx, a.(adapter.Seeder), s, env)
			err = rerr
		}
		if req.Mode == ModeNative {
			return res, err
		}
		d = Delivery{Mode: ModePrompt, Reason: "native session failed: " + err.Error()}
	}

	args, err := a.InitialPromptArgs(PromptText(b, req.Note))
	if err != nil {
		return res, fmt.Errorf("%s cannot take an initial prompt: %w", req.Target.CLI, err)
	}
	if x, ok := a.(adapter.ExtraDirs); ok {
		args = append(x.AddDirArgs(filepath.Dir(path)), args...)
	}
	res.Spec, err = a.LaunchCommand(cwd, args)
	res.Delivery = d
	return res, err
}

// seed writes the bundle as a session of a and verifies it, removing it again
// when it does not read back.
func seed(ctx context.Context, a adapter.Adapter, b Bundle, cwd string, env []string, req Request) (adapter.Session, error) {
	sd := a.(adapter.Seeder)
	turns := b.Turns()
	s, err := sd.Seed(ctx, adapter.SeedRequest{
		Cwd: cwd, Branch: req.Session.Branch, Title: b.Title(), Turns: turns,
		Env: env, Version: req.Version, Now: req.Now,
	})
	if err != nil {
		return s, err
	}
	if err := verifySeed(ctx, a, s, turns, env); err != nil {
		unseed(ctx, sd, s, env)
		return s, err
	}
	return s, nil
}

// unseed removes a session the handoff wrote, also when a cancelled handoff is
// why it goes.
func unseed(ctx context.Context, sd adapter.Seeder, s adapter.Session, env []string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = sd.Unseed(ctx, s, env)
}

// withNote grants the transcript's directory and appends the user's note as
// the first prompt. Flags go before the prompt: claude's --add-dir is variadic.
func withNote(a adapter.Adapter, spec process.Spec, note, path string) (process.Spec, error) {
	if x, ok := a.(adapter.ExtraDirs); ok {
		spec.Args = append(spec.Args, x.AddDirArgs(filepath.Dir(path))...)
	}
	if note = strings.TrimSpace(note); note != "" {
		args, err := a.InitialPromptArgs(note)
		if err != nil {
			return spec, err
		}
		spec.Args = append(spec.Args, args...)
	}
	return spec, nil
}

// workdir is the folder a handoff continues in: the session's own, else
// req.Dir when that folder is gone (moved reports it).
func workdir(req Request) (cwd string, moved bool, err error) {
	sess := req.Session
	if sess.Cwd == "" {
		cwd, err = os.Getwd()
		return cwd, false, err
	}
	if st, err := os.Stat(sess.Cwd); err == nil && st.IsDir() {
		return sess.Cwd, false, nil
	}
	if req.Dir != "" {
		if st, err := os.Stat(req.Dir); err == nil && st.IsDir() {
			return req.Dir, true, nil
		}
	}
	return "", false, fmt.Errorf("project folder %s no longer exists", sess.Cwd)
}

// resolveTarget is the target's launch environment, and whether it is the
// CLI's standard variant. A named variant resolves the way a direct launch
// would; a bare overlay with no variant is merged as is.
func resolveTarget(t Target, cwd string) (env []string, standard bool, err error) {
	if len(t.Env) > 0 && t.Variant == "" {
		env, err := launch.Env(os.Environ(), nil, t.Env)
		return env, false, err
	}
	vs, err := variant.Load()
	if err != nil {
		return nil, false, err
	}
	v, err := vs.Resolve(t.CLI, t.Variant, cwd)
	if err != nil {
		return nil, false, err
	}
	env, err = launch.Env(os.Environ(), v, nil)
	return env, v.IsStandard, err
}

// Build is the transcript document for msgs: the full conversation, or a tail.
func Build(sess adapter.Session, srcName string, msgs []adapter.Message, full bool) string {
	b := NewBundle(sess, srcName, msgs, full)
	return Render(sess, b.Source, b.All, b.Kept, b.Omitted)
}

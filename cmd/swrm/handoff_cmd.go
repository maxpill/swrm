// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/handoff"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

const handoffUsage = "swrm handoff <cli>/<id> --to <cli>[@profile] [--note TEXT] [--summarize] [--mode auto|native|prompt] [--full] [--print] [--dry-run]"

// runHandoff handles `swrm handoff`: continue a session in another CLI. --print
// shows what the target would get and launches nothing; without --to it prints
// the transcript document. --dry-run prints what would run and writes nothing.
func runHandoff(args []string) error {
	key, to, note, mode := "", "", "", ""
	full, printOnly, dryRun, summarize := false, false, false, false
	for i := 0; i < len(args); i++ {
		flag, val, hasVal := strings.Cut(args[i], "=")
		next := func() (string, bool) {
			if hasVal {
				return val, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		var ok bool
		switch flag {
		case "--full", "--print", "--dry-run", "--summarize":
			if hasVal {
				return fmt.Errorf("%s takes no value (got %q)", flag, args[i])
			}
		}
		switch flag {
		case "--full":
			full = true
			continue
		case "--print":
			printOnly = true
			continue
		case "--dry-run":
			dryRun = true
			continue
		case "--summarize":
			summarize = true
			continue
		case "--to":
			to, ok = next()
		case "--note":
			note, ok = next()
		case "--mode":
			mode, ok = next()
		default:
			if strings.HasPrefix(args[i], "-") {
				return fmt.Errorf("unknown flag %q — usage: %s", args[i], handoffUsage)
			}
			if key != "" {
				return fmt.Errorf("usage: %s", handoffUsage)
			}
			key, ok = args[i], true
		}
		if !ok {
			return fmt.Errorf("%s needs a value — usage: %s", flag, handoffUsage)
		}
	}
	forced := handoff.Mode("")
	switch mode {
	case "", "auto":
	case "native", "prompt":
		forced = handoff.Mode(mode)
	default:
		return fmt.Errorf("--mode is auto, native or prompt, not %q", mode)
	}
	if key == "" || (to == "" && !printOnly) {
		return fmt.Errorf("usage: %s — ids come from `swrm sessions`", handoffUsage)
	}
	if cli, id, ok := strings.Cut(key, ":"); ok && !strings.Contains(key, "/") {
		key = cli + "/" + id
	}
	if !strings.Contains(key, "/") {
		return fmt.Errorf("usage: %s — ids come from `swrm sessions`", handoffUsage)
	}

	ctx := context.Background()
	sess, err := findSession(ctx, key)
	if err != nil {
		return err
	}
	src, ok := adapter.ByID(sess.CLI)
	if !ok {
		return fmt.Errorf("no adapter for %q", sess.CLI)
	}
	msgs, err := src.Messages(ctx, *sess)
	if err != nil {
		return fmt.Errorf("%s sessions cannot be handed off: %w", sess.CLI, err)
	}
	srcName := src.Info().DisplayName
	if printOnly && to == "" {
		fmt.Print(adapter.StripControls(handoff.Build(*sess, srcName, msgs, full)))
		return nil
	}

	target, err := handoffTarget(to)
	if err != nil {
		return err
	}
	req := handoff.Request{
		Session: *sess, Source: srcName, Msgs: msgs, Full: full, Target: target,
		Note: note, Mode: forced, Now: time.Now(),
	}
	if cwd, err := os.Getwd(); err == nil {
		req.Dir = cwd
	}
	if a, ok := adapter.ByID(target.CLI); ok {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		det := adapter.DetectAll(dctx, adapter.All())[target.CLI]
		cancel()
		if !printOnly && !det.Installed {
			return fmt.Errorf("%s is not installed; nothing was written (swrm install %s)", a.Info().DisplayName, target.CLI)
		}
		req.Version = det.Version
		if summarize {
			fmt.Fprintf(os.Stderr, "summarizing the earlier turns with %s…\n", a.Info().DisplayName)
			if sum, err := handoff.Summarize(ctx, req); err != nil {
				fmt.Fprintf(os.Stderr, "no summary (%v); listing the earlier requests instead\n", err)
			} else {
				req.Summary, req.SummaryBy = sum, a.Info().DisplayName
			}
		}
	}
	if printOnly {
		return handoff.Print(os.Stdout, req)
	}
	if dryRun {
		return handoffDryRun(req)
	}
	syncBeforeLaunch()
	ictx, stop := interruptible()
	res, err := handoff.Run(ictx, req)
	interrupted := ictx.Err() != nil
	stop()
	if interrupted {
		takeBack(ctx, target.CLI, res)
		return errors.New("handoff interrupted — nothing was launched")
	}
	if err != nil {
		return err
	}
	if res.Delivery.Reason != "" {
		fmt.Fprintf(os.Stderr, "%s: %s\n", res.Delivery.Mode, res.Delivery.Reason)
	}
	guardEnv := res.Env
	if guardEnv == nil {
		guardEnv = os.Environ()
	}
	switch r := guard.CheckAll(ctx, target.CLI, guardEnv); r.Level {
	case guard.Warn:
		fmt.Fprintln(os.Stderr, r.Message)
	case guard.Block:
		takeBack(ctx, target.CLI, res)
		fmt.Fprintln(os.Stderr, r.Message)
		os.Exit(1)
	}
	if res.Env != nil {
		return launch.ExecEnv(res.Spec, res.Env)
	}
	execSpec(res.Spec)
	return nil
}

// takeBack removes a session the handoff wrote that will never be opened.
func takeBack(ctx context.Context, cli string, res handoff.Result) {
	if res.Seeded == nil {
		return
	}
	if a, ok := adapter.ByID(cli); ok {
		_ = a.(adapter.Seeder).Unseed(ctx, *res.Seeded, res.Env)
	}
}

// handoffDryRun prints the delivery and the launch a handoff would make from
// its plan alone: a native session's id exists only once it is written.
func handoffDryRun(req handoff.Request) error {
	p, err := handoff.PreviewOf(req)
	if err != nil {
		return err
	}
	if req.Mode == handoff.ModeNative && p.Delivery.Mode == handoff.ModePrompt {
		return errors.New(p.Delivery.Reason)
	}
	a, ok := adapter.ByID(req.Target.CLI)
	if !ok {
		return fmt.Errorf("no adapter for %s", req.Target.CLI)
	}
	dir := p.Dir
	if dir == "" {
		if dir = req.Session.Cwd; dir == "" {
			dir = req.Dir
		}
	}
	var extra []string
	if x, ok := a.(adapter.ExtraDirs); ok {
		extra = x.AddDirArgs(handoff.Dir())
	}
	var spec process.Spec
	switch p.Delivery.Mode {
	case handoff.ModeFork, handoff.ModeNative:
		if p.Delivery.Mode == handoff.ModeFork {
			spec, err = a.(adapter.Forker).ForkCommand(req.Session)
		} else {
			spec, err = a.ResumeCommand(adapter.Session{CLI: req.Target.CLI, ID: "<new session>", Cwd: dir})
		}
		if err != nil {
			return err
		}
		spec.Args = append(spec.Args, extra...)
		if note := strings.TrimSpace(req.Note); note != "" {
			args, err := a.InitialPromptArgs(note)
			if err != nil {
				return err
			}
			spec.Args = append(spec.Args, args...)
		}
	default:
		args, err := a.InitialPromptArgs(p.Text)
		if err != nil {
			return fmt.Errorf("%s cannot take an initial prompt: %w", req.Target.CLI, err)
		}
		if spec, err = a.LaunchCommand(dir, append(extra, args...)); err != nil {
			return err
		}
	}
	mode := string(p.Delivery.Mode)
	if p.Delivery.Reason != "" {
		mode += " (" + p.Delivery.Reason + ")"
	}
	fmt.Printf("mode: %s\nwould run: %s\nin: %s\ntranscript: written to %s at launch\n(dry run — nothing written)\n",
		adapter.StripControls(mode), adapter.StripControls(shortArgv(spec)), adapter.StripControls(dir), handoff.Dir())
	return nil
}

// shortArgv is a launch for display: a whole conversation passed as a prompt
// is cut to its start.
func shortArgv(spec process.Spec) string {
	parts := []string{spec.Cmd}
	for _, a := range spec.Args {
		parts = append(parts, strconv.Quote(process.ShortArg(a)))
	}
	return strings.Join(parts, " ")
}

// handoffTarget reads "<cli>[@profile]" the way a direct launch does,
// including a bare profile name as the shortcut for its CLI.
func handoffTarget(arg string) (handoff.Target, error) {
	cli, name, err := parseTarget(arg)
	if err != nil {
		return handoff.Target{}, err
	}
	if _, ok := adapter.ByID(cli); ok {
		return handoff.Target{CLI: cli, Variant: name}, nil
	}
	if vs, err := variant.Load(); err == nil {
		v, ok, err := vs.FindAny(arg)
		if err != nil {
			return handoff.Target{}, err
		}
		if ok {
			return handoff.Target{CLI: v.CLI, Variant: v.Name}, nil
		}
	}
	return handoff.Target{}, fmt.Errorf("unknown target %q — a CLI, <cli>@<profile>, or a provider profile's name", arg)
}

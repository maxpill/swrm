// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/a2a"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/delegate"
)

const (
	askUsage       = `swrm ask <cli>[@profile]|<url> "task" [-] [--dir D] [--write] [--timeout 20m] [--json], or swrm ask --continue <cli>/<id> "task"`
	defaultTimeout = 20 * time.Minute
)

type askOptions struct {
	Target   string
	Continue string
	Prompt   string
	Stdin    bool
	Dir      string
	Write    bool
	Timeout  time.Duration
	JSON     bool
	Context  string
}

func (o askOptions) Remote() bool {
	return strings.HasPrefix(o.Target, "http://") || strings.HasPrefix(o.Target, "https://")
}

func parseAskArgs(args []string) (askOptions, error) {
	o := askOptions{Timeout: defaultTimeout}
	args = splitFlags(args, "--dir", "--timeout", "--continue", "--context")
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		switch a {
		case "-":
			o.Stdin = true
			continue
		case "--write":
			o.Write = true
			continue
		case "--json":
			o.JSON = true
			continue
		case "--dir", "--timeout", "--continue", "--context":
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown flag %q — usage: %s", a, askUsage)
			}
			words = append(words, a)
			continue
		}
		if i++; i >= len(args) || args[i] == "" {
			return o, fmt.Errorf("%s needs a value — usage: %s", a, askUsage)
		}
		var err error
		switch a {
		case "--dir":
			o.Dir = args[i]
		case "--continue":
			o.Continue = args[i]
		case "--context":
			o.Context = args[i]
		case "--timeout":
			o.Timeout, err = parseTimeout(args[i])
		}
		if err != nil {
			return o, err
		}
	}
	if o.Continue == "" && len(words) > 0 {
		o.Target, words = words[0], words[1:]
	}
	if len(words) > 1 {
		return o, fmt.Errorf("the task must be one argument, in quotes (got %q after it)", words[1])
	}
	if len(words) == 1 {
		o.Prompt = words[0]
	}
	switch {
	case o.Target == "" && o.Continue == "", o.Prompt == "" && !o.Stdin:
		return o, fmt.Errorf("usage: %s", askUsage)
	case o.Continue != "" && o.Dir != "":
		return o, errors.New("--continue runs in the conversation's own folder; leave out --dir")
	case o.Remote() && (o.Write || o.Dir != ""):
		return o, errors.New("the server decides the folder and whether it may write; leave out --dir and --write")
	case o.Context != "" && !o.Remote():
		return o, errors.New("--context is for an A2A url; continue a local conversation with --continue <cli>/<id>")
	}
	return o, nil
}

func parseTimeout(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("--timeout takes a duration such as 90s or 20m, not %q", s)
	}
	return d, nil
}

// askReply is `swrm ask --json`. Continue is the --continue or --context value
// of the next turn.
type askReply struct {
	Text     string `json:"text"`
	Continue string `json:"continue,omitempty"`
	Error    string `json:"error,omitempty"`
}

func runAsk(args []string) error {
	o, err := parseAskArgs(args)
	if err != nil {
		return err
	}
	if o.Stdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		o.Prompt = strings.TrimSpace(o.Prompt + "\n\n" + string(data))
	}
	ctx, stop := interruptible()
	defer stop()

	var reply askReply
	next := ""
	if o.Remote() {
		if _, err := delegate.Depth(); err != nil {
			return err
		}
		rctx, cancel := context.WithTimeout(ctx, o.Timeout)
		defer cancel()
		reply.Text, reply.Continue, err = a2a.Ask(rctx, o.Target, o.Context, o.Prompt, askNote)
		next = "swrm ask " + o.Target + " --context " + reply.Continue
	} else {
		reply.Text, reply.Continue, err = askLocal(ctx, o)
		next = "swrm ask --continue " + reply.Continue
	}
	if errors.Is(err, context.Canceled) {
		err = errors.New("interrupted")
	}
	if o.JSON {
		if err != nil {
			reply.Error = err.Error()
		}
		if encErr := json.NewEncoder(os.Stdout).Encode(reply); encErr != nil {
			return encErr
		}
	} else if err == nil {
		fmt.Println(adapter.StripControls(reply.Text))
	}
	if reply.Continue != "" {
		askNote("continue with: " + next + ` "…"`)
	}
	return err
}

func askLocal(ctx context.Context, o askOptions) (text, key string, err error) {
	t := delegate.Task{Prompt: o.Prompt, Access: delegate.AccessFor(o.Write), Timeout: o.Timeout, Dir: o.Dir}
	if o.Continue != "" {
		if t.Session, err = findSession(ctx, o.Continue); err != nil {
			return "", "", err
		}
	} else {
		target, err := handoffTarget(o.Target)
		if err != nil {
			return "", "", err
		}
		t.CLI, t.Variant = target.CLI, target.Variant
	}
	syncBeforeLaunch()
	res, err := delegate.Run(ctx, t, askNote, func(ev adapter.TaskEvent) {
		if ev.Tool != nil {
			askNote(strings.TrimSpace(ev.Tool.Name + " " + ev.Tool.Summary))
		}
	})
	if res.SessionID != "" {
		key = res.CLI + "/" + res.SessionID
	}
	return res.Text, key, err
}

func askNote(s string) { fmt.Fprintln(os.Stderr, adapter.StripControls(s)) }

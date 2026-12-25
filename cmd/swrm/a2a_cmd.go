// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/a2a"
	"github.com/maxpill/swrm/internal/adapter"
)

const a2aUsage = "swrm a2a serve <cli>[@profile] --dir D [--write] [--port 7420] [--timeout 20m]"

type a2aOptions struct {
	Target  string
	Dir     string
	Write   bool
	Port    int
	Timeout time.Duration
}

func parseA2AArgs(args []string) (a2aOptions, error) {
	o := a2aOptions{Port: 7420, Timeout: defaultTimeout}
	if len(args) == 0 || args[0] != "serve" {
		return o, fmt.Errorf("usage: %s", a2aUsage)
	}
	args = splitFlags(args[1:], "--dir", "--port", "--timeout")
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--write":
			o.Write = true
			continue
		case "--dir", "--port", "--timeout":
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown flag %q — usage: %s", a, a2aUsage)
			}
			if o.Target != "" {
				return o, fmt.Errorf("one server offers one agent (got %q too) — usage: %s", a, a2aUsage)
			}
			o.Target = a
			continue
		}
		if i++; i >= len(args) || args[i] == "" {
			return o, fmt.Errorf("%s needs a value — usage: %s", a, a2aUsage)
		}
		var err error
		switch a {
		case "--dir":
			o.Dir = args[i]
		case "--port":
			if o.Port, err = strconv.Atoi(args[i]); err != nil || o.Port < 0 || o.Port > 65535 {
				return o, fmt.Errorf("--port takes a port number, not %q", args[i])
			}
		case "--timeout":
			o.Timeout, err = parseTimeout(args[i])
		}
		if err != nil {
			return o, err
		}
	}
	if o.Target == "" {
		return o, fmt.Errorf("usage: %s", a2aUsage)
	}
	if o.Dir == "" {
		return o, errors.New("--dir is required: the one folder this agent works in")
	}
	return o, nil
}

func runA2A(args []string) error {
	o, err := parseA2AArgs(args)
	if err != nil {
		return err
	}
	target, err := handoffTarget(o.Target)
	if err != nil {
		return err
	}
	a, _ := adapter.ByID(target.CLI)
	if _, ok := a.(adapter.TaskRunner); !ok {
		return fmt.Errorf("%s cannot take a task: %w", a.Info().DisplayName, adapter.ErrNotSupported)
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	where := "the token in $" + a2a.TokenEnv
	if os.Getenv(a2a.TokenEnv) == "" {
		where = "the token in " + a2a.TokenPath()
	}
	token, err := a2a.ServerToken()
	if err != nil {
		return err
	}
	syncBeforeLaunch()
	ctx, stop := interruptible()
	defer stop()
	return a2a.Serve(ctx, o.Port, a2a.Config{
		CLI: target.CLI, Variant: target.Variant, Dir: dir, Write: o.Write,
		Timeout: o.Timeout, Token: token, Version: version, Log: askNote,
	}, func(url string) {
		can := "can only read"
		if o.Write {
			can = "can change files"
		}
		askNote(fmt.Sprintf("%s in %s, %s, at %s\nclients need %s; whoever holds it can have the agent read any file you can", o.Target, dir, can, url, where))
	})
}

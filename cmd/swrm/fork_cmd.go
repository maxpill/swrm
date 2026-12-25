// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/session"
)

// runFork handles `swrm fork <cli>/<id> [--at <anchor>] [--list]`.
//
// The TUI's f key is the ordinary way to fork, but a command that does the same
// thing keeps the whole path drivable without a terminal — which is what lets
// the e2e suite cover it.
func runFork(args []string) error {
	opts, err := parseForkArgs(args)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	sess, err := findSession(ctx, opts.Key)
	if err != nil {
		return err
	}
	a, ok := adapter.ByID(sess.CLI)
	if !ok {
		return fmt.Errorf("no adapter for %s", sess.CLI)
	}
	if !a.Capabilities().Fork {
		return fmt.Errorf("%s cannot fork a session — CLIs that can: %s", sess.CLI, strings.Join(forkableCLIs(), ", "))
	}

	msgs, err := a.Messages(ctx, *sess)
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		return fmt.Errorf("session %s has no readable turns to fork from", opts.Key)
	}

	// Anchors are opaque, so listing them is how anyone finds one to pass.
	if opts.List {
		for i, m := range msgs {
			fmt.Printf("%s\t%d/%d\t%s\t%s\n",
				m.Anchor, i+1, len(msgs), m.Speaker, adapter.Truncate(oneLine(adapter.StripControls(m.Text)), 60))
		}
		return nil
	}

	anchor := opts.At
	if anchor == "" {
		anchor = msgs[len(msgs)-1].Anchor // the whole conversation
	}

	fork, err := a.Fork(ctx, *sess, anchor)
	if err != nil {
		return err
	}

	// Record the lineage the same way the TUI does, so a fork made from the
	// shell still shows its origin in the browser.
	cache, err := loadCacheForWrite(config.SessionCachePath())
	if err != nil {
		return err
	}
	if cache.Meta == nil {
		cache.Meta = map[string]*session.SessionMeta{}
	}
	key := session.Key(fork)
	if cache.Meta[key] == nil {
		cache.Meta[key] = &session.SessionMeta{}
	}
	cache.Meta[key].ForkedFrom = session.Key(*sess)
	if err := cache.Save(config.SessionCachePath()); err != nil {
		fmt.Fprintf(os.Stderr, "swrm: forked, but the cache could not record it: %v\n", err)
	}

	forkMsgs, err := a.Messages(ctx, fork)
	if err == nil {
		fmt.Printf("%s\t%d of %d messages\n", key, len(forkMsgs), len(msgs))
	} else {
		fmt.Println(key)
	}
	return nil
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

type forkOptions struct {
	Key  string
	At   string
	List bool
}

func parseForkArgs(args []string) (forkOptions, error) {
	var o forkOptions
	args = splitFlags(args, "--at")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--at":
			if i+1 >= len(args) {
				return o, fmt.Errorf("--at needs a message anchor (see --list)")
			}
			i++
			o.At = args[i]
		case "--list", "-l":
			o.List = true
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown flag %q for swrm fork — accepts --at <anchor>, --list", a)
			}
			if o.Key != "" {
				return o, fmt.Errorf("swrm fork takes one session, got %q and %q", o.Key, a)
			}
			o.Key = a
		}
	}
	if o.Key == "" {
		return o, fmt.Errorf("swrm fork needs a session: `swrm fork <cli>/<id> --list` shows its anchors")
	}
	if o.At != "" && o.List {
		return o, fmt.Errorf("--at and --list do opposite things; pick one")
	}
	return o, nil
}

func forkableCLIs() []string {
	var out []string
	for _, id := range appRegistry.SortedIDs() {
		if a, _ := appRegistry.ByID(id); a.Capabilities().Fork {
			out = append(out, id)
		}
	}
	return out
}

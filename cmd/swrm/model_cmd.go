// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// runModel handles `swrm model [list|set|unset]`.
func runModel(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list", "ls":
		if err := noArgs("model list", args); err != nil {
			return err
		}
		return listModels(os.Stdout, store.Default())
	case "set", "unset":
		o, err := parseModelArgs(sub, args)
		if err != nil {
			return err
		}
		l := store.Default()
		if err := changeModel(l, o); err != nil {
			return err
		}
		return syncAfterChange(l, o.Sync)
	}
	return unknownSub("model", sub)
}

// modelOptions is a parsed `swrm model set|unset`.
type modelOptions struct {
	Target string
	Model  string // empty for unset
	Effort string // empty keeps what is set
	Sync   syncMode
}

func parseModelArgs(sub string, args []string) (modelOptions, error) {
	var o modelOptions
	usage := "swrm model unset <cli>[@profile]"
	want := 1
	if sub == "set" {
		usage, want = "swrm model set <cli>[@profile] <model> [--effort LEVEL]", 2
	}
	var words []string
	args = splitFlags(args, "--effort")
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			words = append(words, args[i+1:]...)
			i = len(args)
		case o.Sync.read(a):
		case a == "--effort" && sub == "set":
			if i+1 >= len(args) || args[i+1] == "" {
				return o, fmt.Errorf("--effort needs a value")
			}
			i++
			o.Effort = args[i]
		case strings.HasPrefix(a, "-"):
			return o, fmt.Errorf("unknown flag %q — usage: %s [--sync|--no-sync]", a, usage)
		default:
			words = append(words, a)
		}
	}
	if len(words) != want || words[want-1] == "" {
		return o, fmt.Errorf("usage: %s", usage)
	}
	cli, name, err := parseTarget(words[0])
	if err != nil {
		return o, err
	}
	o.Target = cli
	if name != "" && name != "standard" {
		o.Target += "@" + name
	}
	if sub == "set" {
		o.Model = words[1]
	}
	return o, nil
}

func changeModel(l store.Layout, o modelOptions) error {
	all := appRegistry.All()
	if o.Model != "" {
		if err := store.CheckModel(o.Target, store.ModelDef{Model: o.Model, Effort: o.Effort}, all); err != nil {
			return err
		}
		if err := ownsSettings(o.Target); err != nil {
			return err
		}
	}
	var now store.ModelDef
	err := l.EditModels(context.Background(), all, func(m store.Models) error {
		had, ok := m[o.Target]
		if o.Model == "" {
			if !ok {
				return fmt.Errorf("the store holds no model for %s — `swrm model` lists them, `swrm sync` records what the CLIs use", o.Target)
			}
			delete(m, o.Target)
			return nil
		}
		now = store.ModelDef{Model: o.Model, Effort: had.Effort}
		if o.Effort != "" {
			now.Effort = o.Effort
		}
		m[o.Target] = now
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", o.Target, now)
	return nil
}

// ownsSettings refuses a profile that is not there or runs on the default home's settings.
func ownsSettings(target string) error {
	cli, name := variant.ParseTarget(target)
	if name == "" {
		return nil
	}
	s, err := variant.Load()
	if err != nil {
		return err
	}
	v, ok := s.Find(cli, name)
	if !ok {
		return fmt.Errorf("no profile %s — `swrm profile list`", target)
	}
	if v.Home == "" {
		return fmt.Errorf("%s has no home of its own, so it runs with %s's settings — set its model through its env (`swrm profile edit %s --env …`)", target, cli, target)
	}
	return nil
}

func listModels(w io.Writer, l store.Layout) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	all := appRegistry.All()
	var installed []adapter.Adapter
	dets := adapter.DetectAll(ctx, all)
	for _, a := range all {
		if dets[a.Info().ID].Installed {
			installed = append(installed, a)
		}
	}
	homes, err := variant.SyncHomes()
	if err != nil {
		return err
	}
	rows, err := l.ModelRows(installed, all, homes)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TARGET\tMODEL\tEFFORT\tWHERE")
	for _, r := range rows {
		v, where := r.Value(), r.Path
		switch {
		case r.Path == "":
			where = "only in the store: no such CLI or profile here"
		case r.Err != nil:
			where = r.Err.Error()
		case r.Store == (store.ModelDef{}) && v != r.Store:
			where += " (not in the store yet)"
		case r.Store != r.CLI:
			where += " (now " + r.CLI.String() + ")"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Target, dash(v.Model), dash(v.Effort), adapter.StripControls(where))
	}
	return tw.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

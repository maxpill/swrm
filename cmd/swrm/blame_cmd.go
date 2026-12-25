// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/blame"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/session"
)

type blameOptions struct {
	Path     string
	From, To int
	JSON     bool
}

var lineSuffix = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)

func parseBlameArgs(args []string) (blameOptions, error) {
	var o blameOptions
	for _, a := range args {
		switch {
		case a == "--json":
			o.JSON = true
		case strings.HasPrefix(a, "-"):
			return o, fmt.Errorf("unknown flag %q for swrm blame — accepts --json", a)
		case o.Path != "":
			return o, fmt.Errorf("swrm blame takes one file, got %q and %q", o.Path, a)
		default:
			o.Path = a
		}
	}
	if o.Path == "" {
		return o, fmt.Errorf("swrm blame needs a file: `swrm blame main.go:10-20`")
	}
	if _, err := os.Stat(o.Path); err == nil {
		return o, nil
	}
	m := lineSuffix.FindStringSubmatch(o.Path)
	if m == nil {
		return o, nil
	}
	o.Path = m[1]
	o.From, _ = strconv.Atoi(m[2])
	o.To = o.From
	if m[3] != "" {
		o.To, _ = strconv.Atoi(m[3])
	}
	if o.From < 1 || o.To < o.From {
		return o, fmt.Errorf("lines %s-%s are not a range", m[2], m[3])
	}
	return o, nil
}

// runBlame handles `swrm blame <file>[:line[-line]] [--json]`.
func runBlame(args []string) error {
	o, err := parseBlameArgs(args)
	if err != nil {
		return err
	}
	ctx, cancel := interruptible()
	defer cancel()
	cache, _ := session.Load(config.SessionCachePath())
	warnScan(session.MergeScan(cache, cache.Scan(ctx, adapter.All())))
	ranges, err := blame.File(ctx, o.Path, o.From, o.To, cache.Sessions)
	if err != nil {
		if len(ranges) == 0 {
			return err
		}
		fmt.Fprintln(os.Stderr, "swrm:", err)
	}
	if o.JSON {
		return json.NewEncoder(os.Stdout).Encode(ranges)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, r := range ranges {
		_, _ = fmt.Fprintln(w, blameRow(r))
	}
	return w.Flush()
}

func blameRow(r blame.Range) string {
	at := strconv.Itoa(r.Start)
	if r.End > r.Start {
		at += "-" + strconv.Itoa(r.End)
	}
	clean := func(s string, n int) string { return adapter.Truncate(oneLine(adapter.StripControls(s)), n) }
	if r.Session == "" {
		from := "not committed"
		if r.Commit != "" {
			from = r.Commit[:min(8, len(r.Commit))] + " " + clean(r.Summary, 60)
		}
		return at + "\tno session found\t\t\t" + from
	}
	said := r.Prompt
	if said == "" {
		said = r.Title
	}
	return fmt.Sprintf("%s\t%s\t%s\t%s\t%s", at, r.Session, r.At.Local().Format("2006-01-02 15:04"), r.Match, clean(said, 70))
}

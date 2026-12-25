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
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/syncer"
)

// runSync reconciles the canonical store with every installed CLI: it adopts
// and pulls back what changed in them, then materializes what the store has.
func runSync(args []string) error {
	opts, err := parseSyncArgs(args)
	if err != nil {
		return err
	}
	l := store.Default()
	if opts.Auto != "" {
		if err := l.Init(); err != nil {
			return err
		}
		return setSyncAuto(l, opts.Auto == "on")
	}
	ctx, stop := interruptible()
	defer stop()
	res, err := syncer.Run(ctx, l, appRegistry, syncer.Request{DryRun: opts.DryRun, Adopt: opts.Adopt, Reconcile: opts.Reconcile})
	return reportSync(os.Stdout, res, err, opts.DryRun)
}

// colorDiff tints added/removed lines when stdout is a terminal.
func colorDiff(diff string) string {
	if fi, err := os.Stdout.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 || os.Getenv("NO_COLOR") != "" {
		return strings.TrimRight(diff, "\n")
	}
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
			lines[i] = "\x1b[32m" + l + "\x1b[0m"
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			lines[i] = "\x1b[31m" + l + "\x1b[0m"
		}
	}
	return strings.Join(lines, "\n")
}

// setSyncAuto flips the on-launch background sync.
func setSyncAuto(l store.Layout, on bool) error {
	err := l.Locked(context.Background(), func() error {
		m, err := store.LoadManifest(l.ManifestPath())
		if err != nil {
			return err
		}
		m.Sync.Auto = &on
		return m.Save(l.ManifestPath())
	})
	if err != nil {
		return err
	}
	if on {
		fmt.Println("sync on launch: on — swrm will reconcile every CLI in the background at startup")
	} else {
		fmt.Println("sync on launch: off — run `swrm sync` yourself")
	}
	return nil
}

// runStore handles `swrm store <subcommand>`.
func runStore(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: swrm store import | swrm store skills")
	}
	l := store.Default()
	switch args[0] {
	case "import":
		if err := l.Init(); err != nil {
			return err
		}
		dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		installed := adapter.InstalledAll(dctx) // a CLI's --version can hang: never under the lock
		cancel()
		return l.Locked(context.Background(), func() error { return storeImport(l, installed) })
	case "skills":
		if err := noArgs("store skills", args[1:]); err != nil {
			return err
		}
		skills, err := l.Skills()
		if err != nil {
			return err
		}
		for _, s := range skills {
			fmt.Println(s)
		}
		return nil
	default:
		return unknownSub("store", args[0])
	}
}

// storeImport adopts skills from every installed CLI's skills dir into the
// canonical store (non-destructive: originals untouched, collisions keep
// the store's copy).
func storeImport(l store.Layout, installed []adapter.Installed) error {
	seen := map[string]bool{}
	for _, in := range installed {
		dir := in.Adapter.ConfigTargets().SkillsDir
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		results, err := l.ImportSkills(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				fmt.Fprintf(os.Stderr, "swrm: %s: %v\n", dir, err)
			}
			continue
		}
		for _, r := range results {
			switch r.Action {
			case "imported":
				fmt.Printf("imported %-28s from %s\n", r.Skill, r.From)
			case "error":
				fmt.Fprintf(os.Stderr, "swrm: %s: %v\n", r.Skill, r.Err)
			}
		}
	}
	fmt.Println("import done — run `swrm sync` to write it to every CLI")
	return nil
}

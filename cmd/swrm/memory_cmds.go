// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

func runMemory(args []string) error {
	if len(args) == 0 {
		return runMemoryList(nil)
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "list", "ls":
		return runMemoryList(rest)
	case "show":
		return runMemoryShow(rest)
	case "check", "audit":
		return runMemoryCheck(rest)
	case "fix":
		return runMemoryFix(rest)
	case "new":
		return runMemoryNew(rest)
	case "edit":
		return runMemoryEdit(rest)
	case "search":
		return runMemorySearch(rest)
	case "sync":
		return runMemorySync(rest)
	default:
		return unknownSub("memory", sub)
	}
}

func runMemoryList(args []string) error {
	typeFilter := ""
	asJSON := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			asJSON = true
		case a == "--type" || a == "-t":
			if i+1 >= len(args) {
				return fmt.Errorf("--type requires a value (user, project, reference, feedback)")
			}
			i++
			typeFilter = strings.ToLower(args[i])
		case strings.HasPrefix(a, "--type="):
			typeFilter = strings.ToLower(strings.TrimPrefix(a, "--type="))
		default:
			return fmt.Errorf("unknown flag %q for swrm memory list — accepts --type <type>, --json", a)
		}
	}

	l := store.Default()
	topics, err := l.MemoryTopics()
	if err != nil {
		return err
	}

	if typeFilter != "" {
		var filtered []store.MemoryTopic
		for _, t := range topics {
			if strings.ToLower(t.Type) == typeFilter {
				filtered = append(filtered, t)
			}
		}
		topics = filtered
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(topics)
	}

	if len(topics) == 0 {
		if typeFilter != "" {
			fmt.Printf("no memory topics found with type %q\n", typeFilter)
		} else {
			fmt.Println("no memory topics found")
		}
		return nil
	}

	fmt.Printf("%-32s %-11s %5s  %s\n", "NAME", "TYPE", "LINES", "DESCRIPTION")
	for _, t := range topics {
		desc := t.Description
		if r := []rune(desc); len(r) > 75 {
			desc = string(r[:72]) + "..."
		}
		threads := ""
		if t.HasOpenThreads {
			threads = "*"
		}
		name := t.Name + threads
		fmt.Printf("%-32s %-11s %5d  %s\n", name, t.Type, t.LineCount, desc)
	}
	fmt.Printf("\n%d topic(s) (* has open threads)\n", len(topics))
	return nil
}

func runMemoryShow(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("swrm memory show needs a topic name")
	}
	path, err := memoryTopicPath(store.Default(), args[0])
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}

// memoryTopicPath finds a topic by file name, or by name without its type
// prefix. A name is never a path: `../x` must not reach outside the store.
func memoryTopicPath(l store.Layout, arg string) (string, error) {
	name := strings.TrimSuffix(arg, ".md")
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid memory topic name %q", arg)
	}
	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}
	path := filepath.Join(memDir, name+".md")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	topics, err := l.MemoryTopics()
	if err != nil {
		return "", err
	}
	for _, t := range topics {
		if t.Name == name || strings.TrimPrefix(t.Name, t.Type+"-") == name {
			return t.Path, nil
		}
	}
	return "", fmt.Errorf("memory topic %q not found", name)
}

func runMemoryFix(args []string) error {
	return runMemoryCheck(append([]string{"--fix"}, args...))
}

func runMemoryCheck(args []string) error {
	asJSON := false
	autoFix := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--fix", "-f":
			autoFix = true
		default:
			return fmt.Errorf("unknown flag %q for swrm memory check — accepts --fix, --json", a)
		}
	}

	l := store.Default()
	if !l.MemoryActive() {
		if asJSON {
			fmt.Println("[]")
		} else {
			fmt.Printf("no personal memory: %s has no MEMORY.md (`swrm memory new` starts one)\n", l.MemoryDir())
		}
		return nil
	}
	if autoFix {
		var added, removed []string
		err := l.Locked(context.Background(), func() (err error) {
			added, removed, err = l.ReconcileIndex(false, true)
			return err
		})
		if err != nil {
			return fmt.Errorf("reconcile memory index: %w", err)
		}
		out := os.Stdout
		if asJSON {
			out = os.Stderr
		}
		for _, f := range added {
			_, _ = fmt.Fprintf(out, "✓ indexed %s in MEMORY.md\n", f)
		}
		for _, f := range removed {
			_, _ = fmt.Fprintf(out, "✓ removed dead link to %s from MEMORY.md (backup in %s)\n", f, l.BackupsDir())
		}
	}

	issues, err := l.CheckMemory()
	if err != nil {
		return err
	}
	errorCount := 0
	for _, iss := range issues {
		if iss.Severity == "error" {
			errorCount++
		}
	}
	failed := func() error {
		if errorCount > 0 {
			return fmt.Errorf("memory audit failed with %d error(s)", errorCount)
		}
		return nil
	}

	if asJSON {
		if issues == nil {
			issues = []store.MemoryIssue{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(issues); err != nil {
			return err
		}
		return failed()
	}

	if len(issues) == 0 {
		topics, _ := l.MemoryTopics()
		fmt.Printf("✓ %d topics in sync, MEMORY.md index consistent\n", len(topics))
		return nil
	}

	for _, iss := range issues {
		icon := "⚠"
		if iss.Severity == "error" {
			icon = "✗"
		}
		fmt.Printf("%s [%s] %s: %s\n", icon, iss.Severity, iss.File, iss.Message)
	}

	fmt.Printf("\n%d issue(s) found in personal memory (%d errors)\n", len(issues), errorCount)
	return failed()
}

func runMemoryNew(args []string) error {
	name := ""
	topicType := "project"
	desc := ""
	editNow := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--type" || a == "-t":
			if i+1 >= len(args) {
				return fmt.Errorf("--type requires a value (user, project, reference, feedback)")
			}
			i++
			topicType = strings.ToLower(args[i])
		case strings.HasPrefix(a, "--type="):
			topicType = strings.ToLower(strings.TrimPrefix(a, "--type="))
		case a == "--desc" || a == "-d":
			if i+1 >= len(args) {
				return fmt.Errorf("--desc requires a value")
			}
			i++
			desc = args[i]
		case strings.HasPrefix(a, "--desc="):
			desc = strings.TrimPrefix(a, "--desc=")
		case a == "--edit" || a == "-e":
			editNow = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q for swrm memory new", a)
		default:
			if name == "" {
				name = a
			} else {
				return fmt.Errorf("unexpected argument %q for swrm memory new", a)
			}
		}
	}

	if name == "" {
		return fmt.Errorf("swrm memory new needs a name: `swrm memory new <name> [--type user|project|reference|feedback] [--desc \"...\"]`")
	}

	l := store.Default()
	var targetPath string
	err := l.Locked(context.Background(), func() (err error) {
		targetPath, err = l.NewMemory(name, topicType, desc)
		return err
	})
	if err != nil {
		return err
	}
	fmt.Printf("created memory topic %s (%s)\n", strings.TrimSuffix(filepath.Base(targetPath), ".md"), targetPath)

	if editNow {
		_, err = openInEditor(targetPath)
	}
	return err
}

func runMemoryEdit(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("swrm memory edit needs a topic name")
	}
	path, err := memoryTopicPath(store.Default(), args[0])
	if err != nil {
		return err
	}
	fmt.Println(path)
	_, err = openInEditor(path)
	return err
}

func runMemorySearch(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("swrm memory search needs a query: `swrm memory search <pattern>`")
	}
	query := strings.Join(args, " ")

	l := store.Default()
	results, err := l.SearchMemory(query)
	if err != nil {
		return err
	}

	if len(results) == 0 {
		fmt.Printf("no matches found for %q in memory\n", query)
		return nil
	}

	for _, hit := range results {
		fmt.Printf("%s:%d: %s\n", hit.File, hit.Line, strings.TrimSpace(hit.Content))
	}
	fmt.Printf("\n%d match(es) across memory\n", len(results))
	return nil
}

func runMemorySync(args []string) error {
	dryRun := false
	reconcile := false

	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dryRun = true
		case "--reconcile":
			reconcile = true
		default:
			return fmt.Errorf("unknown flag %q for swrm memory sync — accepts --dry-run, --reconcile", a)
		}
	}

	l := store.Default()
	if !l.MemoryActive() {
		fmt.Printf("no personal memory: %s has no MEMORY.md (`swrm memory new` starts one)\n", l.MemoryDir())
		return nil
	}
	so := store.SyncOptions{DryRun: dryRun, Reconcile: reconcile, Registry: appRegistry, Homes: variant.SyncHomes}
	rep, err := l.SyncMemoryLinks(context.Background(), so, true)
	if err != nil {
		return err
	}
	for _, f := range rep.Indexed {
		fmt.Printf("%-12s memory %-20s indexed in MEMORY.md\n", "store", f)
	}
	for _, f := range rep.Pruned {
		fmt.Printf("%-12s memory %-20s unlinked stale from MEMORY.md\n", "store", f)
	}

	slices.SortStableFunc(rep.Actions, func(a, b store.MemoryAction) int {
		return strings.Compare(a.CLI, b.CLI)
	})

	for _, act := range rep.Actions {
		line := fmt.Sprintf("%-12s memory %-20s %s", act.CLI, act.Target, act.Action)
		if act.Detail != "" {
			line += " — " + act.Detail
		}
		fmt.Println(line)
	}
	for _, note := range rep.Notes {
		fmt.Println(note)
	}
	return syncErrors(store.SyncReport{Errs: rep.Errs})
}

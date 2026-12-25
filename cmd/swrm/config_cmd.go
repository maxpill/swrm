// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/configbundle"
	"github.com/maxpill/swrm/internal/gh"
	"github.com/maxpill/swrm/internal/store"
)

// One scanner for the whole command: a fresh bufio.Scanner per question reads ahead and swallows later answers
// when stdin is a pipe.
var configStdin = bufio.NewScanner(os.Stdin)

func runConfig(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: swrm config export|import …")
	}
	switch args[0] {
	case "export":
		return runConfigExport(args[1:])
	case "import":
		return runConfigImport(args[1:])
	}
	return fmt.Errorf("unknown: swrm config %s — expected export or import", args[0])
}

// runConfigExport bundles the canonical store plus a reference snapshot of
// each CLI's config, redacting secrets unless told otherwise, and optionally
// publishes it through gh.
func runConfigExport(args []string) error {
	o, err := parseConfigExportArgs(args)
	if err != nil {
		return err
	}
	// Fail before reading anything if the upload can't work.
	if o.Upload() && !o.DryRun {
		if _, err := gh.LookPath(); err != nil {
			return err
		}
	}

	ctx := context.Background()
	l := store.Default()

	// Built without redaction first so the scan can report what is actually
	// there, then redacted in place once the answer is in.
	b, err := configbundle.Collect(ctx, l, version, false, o.Memory, appRegistry)
	if err != nil {
		return err
	}
	found := configbundle.Scan(b)
	printScan(found)

	redact := !o.WithSecrets
	if !o.WithSecrets && len(found) > 0 && !o.Yes && interactive() {
		redact = ask("Strip API keys before saving? [Y/n] ", true)
	}
	if redact {
		b, err = configbundle.Collect(ctx, l, version, true, o.Memory, appRegistry)
		if err != nil {
			return err
		}
	}
	if !redact && len(found) > 0 {
		fmt.Fprintln(os.Stderr, "warning: this bundle contains real credentials")
		if o.Upload() {
			fmt.Fprintln(os.Stderr,
				`note: a "secret" gist is unlisted, not private — anyone with the URL can read it in plaintext.`)
		}
	}

	var buf bytes.Buffer
	if err := configbundle.Write(&buf, b); err != nil {
		return err
	}
	summary := fmt.Sprintf("%d files  %d vendor  %s  %s",
		len(b.Files), len(b.Vendor), redactionSummary(b, redact), humanSize(buf.Len()))

	if o.DryRun {
		fmt.Printf("would write %s  (%s)\n", exportName(o), summary)
		return nil
	}

	if o.Out == "-" {
		fmt.Fprintf(os.Stderr, "%s\n", summary)
		_, err := os.Stdout.Write(buf.Bytes())
		return err
	}

	name := exportName(o)
	if err := writeBundleFile(name, buf.Bytes(), o.Force); err != nil {
		return err
	}
	fmt.Printf("%s  %s\n", name, summary)

	if !o.Upload() {
		return nil
	}
	return upload(ctx, o, buf.Bytes(), filepath.Base(name), redact)
}

// writeBundleFile refuses to replace an existing file unless force is set, and
// a bundle is never world-readable even over an old 0644 file. It is written
// beside the target and renamed over it, so a failed write leaves the old one.
func writeBundleFile(name string, data []byte, force bool) error {
	if _, err := os.Lstat(name); err == nil && !force {
		return fmt.Errorf("%s already exists — pass -f to overwrite it", name)
	}
	return config.WriteFileAtomic(name, data, 0o600)
}

// upload publishes the bundle, confirming first when there is a terminal to
// ask. With secrets in the payload the default answer flips to no.
func upload(ctx context.Context, o configExportOptions, body []byte, filename string, redacted bool) error {
	dest := "a secret gist"
	if o.Public {
		dest = "a PUBLIC gist"
	}
	if o.Repo != "" {
		dest = fmt.Sprintf("github.com/%s:%s", o.Repo, o.Path)
	}
	if !o.Yes && interactive() {
		if !ask(fmt.Sprintf("upload to %s? [%s] ", dest, yn(redacted)), redacted) {
			return nil
		}
	}

	msg := o.Message
	if msg == "" {
		msg = "swrm config bundle " + time.Now().UTC().Format("2006-01-02")
	}
	if o.Repo != "" {
		sha, exists, err := gh.ContentsGet(ctx, o.Repo, o.Path)
		if err != nil {
			return err
		}
		if !exists {
			sha = ""
		}
		url, err := gh.ContentsPut(ctx, o.Repo, o.Path, body, msg, sha)
		if err != nil {
			return err
		}
		fmt.Println(url)
		return nil
	}
	url, err := gh.GistCreate(ctx, body, o.Public, msg, filename)
	if err != nil {
		return err
	}
	fmt.Println(url)
	return nil
}

// runConfigImport merges a bundle into the store. Nothing is overwritten
// without --force, and a redacted value is never written over a real one.
func runConfigImport(args []string) error {
	o, err := parseConfigImportArgs(args)
	if err != nil {
		return err
	}
	data, err := readSource(context.Background(), o.Source)
	if err != nil {
		return err
	}
	b, err := configbundle.Read(bytes.NewReader(data))
	if err != nil {
		return err
	}
	l := store.Default()
	if !o.DryRun {
		if err := l.Init(); err != nil {
			return err
		}
	}

	fmt.Printf("bundle from %s, swrm %s, %s",
		b.Created.Format("2006-01-02 15:04"), b.SwrmVersion, redactedWord(b.Redacted))
	if b.Hostname != "" {
		fmt.Printf(" (%s)", b.Hostname)
	}
	fmt.Println()

	if !o.DryRun && !o.Yes && interactive() {
		_, statErr := os.Stat(o.Source)
		gist := o.Source != "-" && statErr != nil && isGistRef(o.Source)
		ok, err := confirmImport(l, b, o, gist)
		if err != nil || !ok {
			return err
		}
	}

	ctx, stop := interruptible()
	defer stop()
	var actions []configbundle.ApplyAction
	err = l.Locked(ctx, func() (err error) {
		actions, err = configbundle.Apply(l, b, configbundle.ApplyOptions{
			Force:       o.Force,
			PruneSkills: o.PruneSkills,
			Memory:      o.Memory,
			DryRun:      o.DryRun,
		})
		return err
	})
	if errors.Is(err, context.Canceled) {
		return errors.New("config import interrupted — nothing was written")
	}
	if err != nil {
		return err
	}
	applyErr := printApply(actions, o.DryRun)
	changed := slices.ContainsFunc(actions, func(a configbundle.ApplyAction) bool {
		return a.Action == configbundle.Written || a.Action == configbundle.Pruned
	})
	if o.DryRun || !changed {
		return applyErr
	}
	return errors.Join(applyErr, syncAfterChange(l, o.Sync))
}

// confirmImport shows what the import would write, MCP commands included,
// then asks. A gist is someone else's config, so it defaults to no.
func confirmImport(l store.Layout, b configbundle.Bundle, o configImportOptions, gist bool) (bool, error) {
	var plan []configbundle.ApplyAction
	err := l.Locked(context.Background(), func() (err error) {
		plan, err = configbundle.Apply(l, b, configbundle.ApplyOptions{
			Force: o.Force, PruneSkills: o.PruneSkills, Memory: o.Memory, DryRun: true,
		})
		return err
	})
	if err != nil {
		return false, err
	}
	if err := printApply(plan, true); err != nil {
		return false, err
	}
	verb := "merge into"
	if o.Force {
		verb = "OVERWRITE files in"
	}
	def := !gist
	return ask(fmt.Sprintf("%s %s? [%s] ", verb, l.Root, yn(def)), def), nil
}

// readSource resolves a local path, stdin, or a gist.
func readSource(ctx context.Context, src string) ([]byte, error) {
	if src == "-" {
		return readAllStdin()
	}
	if _, err := os.Stat(src); err == nil {
		return os.ReadFile(src)
	}
	if isGistRef(src) {
		if _, err := gh.LookPath(); err != nil {
			return nil, err
		}
		return gh.GistFetch(ctx, src)
	}
	return nil, fmt.Errorf("no such bundle %q — pass a file, a gist url or id, or - for stdin", src)
}

func readAllStdin() ([]byte, error) {
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(os.Stdin); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// isGistRef recognizes a gist URL or a bare hex id.
func isGistRef(s string) bool {
	if strings.Contains(s, "gist.github.com") {
		return true
	}
	id := gh.GistID(s)
	if len(id) < 20 || id != s {
		return false
	}
	for _, r := range id {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// printScan reports on stderr, not stdout: `-o -` writes the bundle itself to
// stdout and a progress line in the middle of it would corrupt the JSON.
func printScan(found []configbundle.Redaction) {
	if len(found) == 0 {
		fmt.Fprintln(os.Stderr, "no secrets detected")
		return
	}
	total := 0
	byPath := map[string][]configbundle.Redaction{}
	var paths []string
	for _, r := range found {
		total += r.Count
		if _, seen := byPath[r.Path]; !seen {
			paths = append(paths, r.Path)
		}
		byPath[r.Path] = append(byPath[r.Path], r)
	}
	sort.Strings(paths)
	fmt.Fprintf(os.Stderr, "scanning for secrets… found %d across %d files\n", total, len(paths))
	for _, p := range paths {
		var kinds []string
		for _, r := range byPath[p] {
			kinds = append(kinds, fmt.Sprintf("%d %s", r.Count, r.Kind))
		}
		fmt.Fprintf(os.Stderr, "  %-40s %s\n", p, strings.Join(kinds, ", "))
	}
}

func printApply(actions []configbundle.ApplyAction, dryRun bool) error {
	counts := map[configbundle.Action]int{}
	var failed error
	for _, a := range actions {
		counts[a.Action]++
		switch a.Action {
		case configbundle.Unchanged:
			continue
		case configbundle.Failed:
			fmt.Fprintf(os.Stderr, "swrm: %s: %v\n", a.Path, a.Err)
			failed = fmt.Errorf("%d file(s) could not be imported", counts[configbundle.Failed])
		default:
			line := fmt.Sprintf("  %-14s %s", a.Action, a.Path)
			if a.Backup != "" {
				line += "  (backup: " + a.Backup + ")"
			}
			fmt.Println(line)
			if a.Action == configbundle.SkippedUnsafe {
				fmt.Printf("      refused  %v\n", a.Err)
			}
			if dryRun || a.Action == configbundle.SkippedUnsafe {
				for _, c := range a.Commands {
					fmt.Println("      runs  " + c)
				}
				for _, r := range a.Allows {
					fmt.Println("      allows without asking  " + adapter.StripControls(r))
				}
				for _, v := range a.Variants {
					fmt.Println("      profile  " + v)
				}
			}
		}
	}
	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	fmt.Printf("%s %d, unchanged %d, skipped %d\n", verb,
		counts[configbundle.Written],
		counts[configbundle.Unchanged],
		counts[configbundle.SkippedExists]+counts[configbundle.SkippedRedacted]+counts[configbundle.SkippedUnsafe])
	if counts[configbundle.SkippedExists] > 0 {
		fmt.Println("(--force overwrites what differs, backing each file up first)")
	}
	if counts[configbundle.SkippedRedacted] > 0 {
		fmt.Println("(skipped-redacted: the bundle was exported without secrets — those values stay as they are)")
	}
	return failed
}

func exportName(o configExportOptions) string {
	if o.Out != "" {
		return o.Out
	}
	return "swrm-config-" + time.Now().Format("2006-01-02") + ".json"
}

func redactionSummary(b configbundle.Bundle, redacted bool) string {
	if !redacted {
		return "SECRETS INCLUDED"
	}
	total := 0
	for _, r := range b.Redactions {
		total += r.Count
	}
	return fmt.Sprintf("redacted %d secrets", total)
}

func redactedWord(redacted bool) string {
	if redacted {
		return "secrets redacted"
	}
	return "secrets included"
}

func yn(defaultYes bool) string {
	if defaultYes {
		return "Y/n"
	}
	return "y/N"
}

func humanSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}

// interactive reports whether there is a terminal to ask. Without one, flags
// decide everything and stdin is left alone — it may be carrying the bundle.
func interactive() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// ask reads one yes/no answer, defaulting on a bare Enter or EOF.
func ask(prompt string, def bool) bool {
	fmt.Print(prompt)
	if !configStdin.Scan() {
		fmt.Println()
		return def
	}
	switch strings.ToLower(strings.TrimSpace(configStdin.Text())) {
	case "":
		return def
	case "y", "yes":
		return true
	default:
		return false
	}
}

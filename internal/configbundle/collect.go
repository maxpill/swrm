// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// Collect builds a bundle from the live store plus a reference-only snapshot
// of every installed CLI's config targets. swrmVersion is a parameter rather
// than read from a global so nothing here depends on how the binary was built.
//
// Which files travel is an allowlist of store roots, never a walk of the whole
// config home minus exclusions: a cache or state directory added later cannot
// silently join the bundle.
//
// A zero reg falls back to the package-level adapter set (adapter.InstalledAll).
func Collect(ctx context.Context, l store.Layout, swrmVersion string, redact, memory bool, reg adapter.Registry) (Bundle, error) {
	b := Bundle{
		SwrmBundle:  SchemaVersion,
		Created:     nowUTC(),
		SwrmVersion: swrmVersion,
		Redacted:    redact,
	}
	if h, err := os.Hostname(); err == nil {
		b.Hostname = h
	}

	files, err := collectStore(l, memory)
	if err != nil {
		return Bundle{}, err
	}
	b.Files = files
	for i := range b.Files {
		b.Files[i] = portableVariantHomes(b.Files[i])
	}

	vendor, err := collectVendor(ctx, reg)
	if err != nil {
		return Bundle{}, err
	}
	b.Vendor = vendor

	if redact {
		for i := range b.Files {
			var n int
			if b.Files[i], n = redactVariantEnv(b.Files[i]); n > 0 {
				b.Redactions = append(b.Redactions, Redaction{Path: b.Files[i].Path, Kind: "variant-env", Count: n})
			}
			if b.Files[i], n = redactMCPValues(b.Files[i]); n > 0 {
				b.Redactions = append(b.Redactions, Redaction{Path: b.Files[i].Path, Kind: "mcp-value", Count: n})
			}
		}
		b.Files, b.Redactions = redactAll(b.Files, b.Redactions)
		for i := range b.Vendor {
			var n int
			if b.Vendor[i], n = redactMCPValues(b.Vendor[i]); n > 0 {
				b.Redactions = append(b.Redactions, Redaction{Path: b.Vendor[i].Path, Kind: "mcp-value", Count: n})
			}
		}
		b.Vendor, b.Redactions = redactAll(b.Vendor, b.Redactions)
	}
	return b, nil
}

// portableVariantHomes writes homes under the exporter's home as "~/...";
// expandVariantHomes points them at the importer's on apply.
func portableVariantHomes(f File) File {
	userHome, err := config.UserHome()
	if f.Path != prefixSwrm+"variants.toml" || f.Text == "" || err != nil {
		return f
	}
	var s variant.Store
	if _, err := toml.Decode(f.Text, &s); err != nil {
		return f
	}
	changed := false
	for i, v := range s.Variants {
		if rel, err := filepath.Rel(userHome, v.Home); v.Home != "" && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			s.Variants[i].Home = strings.TrimSuffix("~/"+filepath.ToSlash(rel), "/.")
			changed = true
		}
	}
	var buf bytes.Buffer
	if !changed || toml.NewEncoder(&buf).Encode(s) != nil {
		return f
	}
	f.Text = buf.String()
	return f
}

// Scan reports what redaction would remove, without redacting anything — what
// the interactive prompt shows before the user decides.
func Scan(b Bundle) []Redaction {
	var out []Redaction
	for _, group := range [][]File{b.Files, b.Vendor} {
		for _, f := range group {
			if f.Text == "" {
				continue
			}
			_, found := Redact(f.Text)
			if _, n := redactMCPValues(f); n > 0 {
				out = append(out, Redaction{Path: f.Path, Kind: "mcp-value", Count: n})
			}
			if _, n := redactVariantEnv(f); n > 0 {
				out = append(out, Redaction{Path: f.Path, Kind: "variant-env", Count: n})
			}
			for _, fd := range found {
				out = append(out, Redaction{Path: f.Path, Kind: fd.Kind, Count: fd.Count})
			}
		}
	}
	return out
}

func redactAll(files []File, into []Redaction) ([]File, []Redaction) {
	for i := range files {
		if files[i].Text == "" {
			continue
		}
		clean, found := Redact(files[i].Text)
		files[i].Text = clean
		for _, fd := range found {
			into = append(into, Redaction{Path: files[i].Path, Kind: fd.Kind, Count: fd.Count})
		}
	}
	return files, into
}

// collectStore gathers swrm's own canonical config. Never collected:
// state/ (the materialize lock and backups), cache/, handoff/, and
// accounts/<cli>/<name>/ — the isolated vendor homes, which are large and hold
// the vendors' own live credentials.
func collectStore(l store.Layout, memory bool) ([]File, error) {
	home := config.Home()
	var out []File

	single := []string{
		l.ManifestPath(),
		l.RulesFile(),
		l.MCPFile(),
		l.HookPolicyPath(),
		l.ModelsFile(),
		variant.LegacyAccountsPath(),
		variant.StorePath(),
	}
	for _, p := range single {
		f, ok, err := readOne(p, home)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, f)
		}
	}

	// Personal memory is opt-in: a bundle is meant to be shared, memory is not.
	dirs := []string{l.SkillsDir(), l.CommandsDir(), l.AgentsDir()}
	if memory {
		dirs = append(dirs, l.MemoryDir())
	}
	for _, dir := range dirs {
		files, err := readTree(dir, home)
		if err != nil {
			return nil, err
		}
		out = append(out, files...)
	}
	return out, nil
}

// readOne reads a single store file. A missing file is not an error — a fresh
// install has almost none of them.
func readOne(abs, home string) (File, bool, error) {
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return File{}, false, nil
		}
		return File{}, false, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return File{}, false, err
	}
	bp, err := bundlePath(abs, home)
	if err != nil {
		return File{}, false, err
	}
	return newFile(bp, data, info.Mode()), true, nil
}

func readTree(dir, home string) ([]File, error) {
	resolvedDir := dir
	if target, err := filepath.EvalSymlinks(dir); err == nil {
		if st, err := os.Stat(target); err == nil && st.IsDir() {
			resolvedDir = target
		}
	}
	return walkTree(resolvedDir, dir, home, map[string]bool{resolvedDir: true})
}

// walkTree emits the files under real with their paths taken from logical, so
// a symlinked directory is exported under its link name. seen holds the real
// directories on the current walk, which breaks link cycles.
func walkTree(real, logical, home string, seen map[string]bool) ([]File, error) {
	var out []File
	err := filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(real, p)
		if err != nil {
			return err
		}
		// A skill author's own symlink is followed to its content, the way
		// store.CopyDir already does; one broken link must not fail the whole
		// export.
		src := p
		if !d.Type().IsRegular() {
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil {
				return nil
			}
			st, err := os.Stat(resolved)
			if err != nil {
				return nil
			}
			if st.IsDir() {
				if seen[resolved] {
					return nil
				}
				seen[resolved] = true
				sub, err := walkTree(resolved, filepath.Join(logical, rel), home, seen)
				delete(seen, resolved)
				out = append(out, sub...)
				return err
			}
			src = resolved
		}
		info, err := os.Stat(src)
		if err != nil {
			return nil
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		bp, err := bundlePath(filepath.Join(logical, rel), home)
		if err != nil {
			return err
		}
		out = append(out, newFile(bp, data, info.Mode()))
		return nil
	})
	return out, err
}

// bundlePath turns an absolute path under the config home into its
// "swrm/…" bundle path, so nothing in the bundle records where the operator's
// home directory is.
func bundlePath(abs, home string) (string, error) {
	rel, err := filepath.Rel(home, abs)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%s is outside swrm's config home", abs)
	}
	return prefixSwrm + rel, nil
}

// collectVendor snapshots each installed CLI's rules, MCP and hook config —
// reference only, never written back on import; that is sync's job.
//
// SkillsDir is deliberately skipped: it is a farm of symlinks into the store
// that sync regenerates.
func collectVendor(ctx context.Context, reg adapter.Registry) ([]File, error) {
	installed := installedAdapters(ctx, reg)
	var out []File
	var srcs []string
	seen := map[string]struct{}{}

	for _, a := range installed {
		id := a.Info().ID
		t := a.ConfigTargets()
		for _, want := range []struct{ label, path string }{
			{"rules", t.RulesFile},
			{"mcp", t.MCP.Path},
			{"hooks", t.Hooks.ConfigPath},
		} {
			if want.path == "" {
				continue
			}
			resolved, err := filepath.EvalSymlinks(want.path)
			if err != nil {
				continue // not created yet — nothing to snapshot
			}
			if _, dup := seen[resolved]; dup {
				continue
			}
			// ~/.codex/AGENTS.md and ~/.gemini/AGENTS.md are commonly symlinks
			// to ~/.claude/CLAUDE.md; the same physical file must appear once.
			if sameAsAny(srcs, want.path) {
				continue
			}
			info, err := os.Stat(resolved)
			if err != nil || info.IsDir() {
				continue
			}
			data, err := os.ReadFile(resolved)
			if err != nil {
				continue
			}
			// Claude's MCP file is its whole state file; take the servers only.
			if want.label == "mcp" && t.MCP.Format == adapter.MCPClaudeCodeJSON {
				if data, err = onlyKey(data, t.MCP.ServersKey); err != nil {
					continue
				}
			}
			// A hooks file can be the CLI's whole settings (Claude's holds env
			// and apiKeyHelper); take the hook entries only.
			if want.label == "hooks" && t.Hooks.Binding.RootKey != "" {
				if data, err = onlyKey(data, t.Hooks.Binding.RootKey); err != nil {
					continue
				}
			}
			seen[resolved] = struct{}{}
			srcs = append(srcs, want.path)
			out = append(out, newFile(prefixVendor+id+"/"+want.label, data, info.Mode()))
		}
	}
	return out, nil
}

// onlyKey keeps one top-level key of a JSON object.
func onlyKey(data []byte, key string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return json.MarshalIndent(map[string]json.RawMessage{key: doc[key]}, "", "  ")
}

// installedAdapters returns the registry's installed adapters. A zero Registry falls back to adapter.InstalledAll.
func installedAdapters(ctx context.Context, reg adapter.Registry) []adapter.Adapter {
	if reg.All() != nil {
		out := make([]adapter.Adapter, 0)
		for _, ins := range reg.Installed(ctx) {
			out = append(out, ins.Adapter)
		}
		return out
	}
	installed := adapter.InstalledAll(ctx)
	out := make([]adapter.Adapter, len(installed))
	for i, ins := range installed {
		out[i] = ins.Adapter
	}
	return out
}

func nowUTC() time.Time { return time.Now().UTC().Truncate(time.Second) }

func sameAsAny(paths []string, p string) bool {
	for _, existing := range paths {
		if store.SameFile(existing, p) {
			return true
		}
	}
	return false
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
	"github.com/maxpill/swrm/internal/variant"
)

// ApplyOptions controls how an import resolves a store that already has
// content. An import is a merge, not a replace.
type ApplyOptions struct {
	// Force overwrites a file whose content differs from the bundle's, after
	// backing the existing one up. Without it, a conflict is reported and
	// skipped.
	Force bool
	// PruneSkills moves store skills the bundle doesn't have into the
	// backups directory. Off by default: a skill nobody asked to remove
	// should not leave the store.
	PruneSkills bool
	// Memory imports personal memory files, which export also leaves out unless asked.
	Memory bool
	DryRun bool
}

// Action names what happened, or would happen, to one path.
type Action string

const (
	Written         Action = "written"
	Unchanged       Action = "unchanged"
	SkippedExists   Action = "skipped-exists"
	SkippedRedacted Action = "skipped-redacted"
	SkippedUnsafe   Action = "skipped-unsafe"
	Pruned          Action = "pruned"
	Failed          Action = "failed"
)

// ApplyAction is one entry of the import report. A dry run produces the same
// list as a real run, so one renderer covers both.
type ApplyAction struct {
	Path   string
	Action Action
	Backup string
	Err    error
	// Commands lists every MCP server command a written servers.toml would
	// install, so a dry run shows what will run on this machine.
	Commands []string
	// Variants describes each variant a written variants.toml would add, so
	// a dry run shows the env, home and default flag an import would set.
	Variants []string
	// Allows lists every pattern a written policy.toml would let run without asking.
	Allows []string
}

// Apply imports a bundle's canonical files into the store. It never touches
// Bundle.Vendor — those snapshots exist to read, and regenerating a vendor
// config is `swrm sync`'s job and only its job.
func Apply(l store.Layout, b Bundle, opts ApplyOptions) ([]ApplyAction, error) {
	home := config.Home()
	out := make([]ApplyAction, 0, len(b.Files))
	for _, f := range b.Files {
		out = append(out, applyOne(l, home, f, opts))
	}
	if opts.PruneSkills {
		pruned, err := pruneSkills(l, b, opts.DryRun)
		if err != nil {
			return out, err
		}
		out = append(out, pruned...)
	}
	return out, nil
}

func applyOne(l store.Layout, home string, f File, opts ApplyOptions) ApplyAction {
	target, err := targetPath(home, f.Path)
	if err != nil {
		return ApplyAction{Path: f.Path, Action: Failed, Err: err}
	}
	if !allowedTarget(l, target) {
		return ApplyAction{Path: f.Path, Action: Failed, Err: fmt.Errorf("%q is not a path a bundle may write", f.Path)}
	}
	if err := containedTarget(l, target); err != nil {
		return ApplyAction{Path: f.Path, Action: Failed, Err: err}
	}
	data, err := f.Bytes()
	if err != nil {
		return ApplyAction{Path: f.Path, Action: Failed, Err: err}
	}

	// A placeholder is not a value anyone meant to have. Refusing is not
	// overridable by Force: Force means "trust the bundle over what is on
	// disk", never "replace a working credential with the word REDACTED".
	if HasPlaceholder(string(data)) {
		return ApplyAction{Path: f.Path, Action: SkippedRedacted}
	}

	commands, err := validateContent(l, target, data)
	if err != nil {
		return ApplyAction{Path: f.Path, Action: Failed, Err: err}
	}
	if !opts.Memory && within(target, l.MemoryDir()) {
		return ApplyAction{Path: f.Path, Action: SkippedUnsafe, Err: errors.New("personal memory (--memory imports it)")}
	}
	var variants []string
	if target == variant.StorePath() || target == variant.LegacyAccountsPath() {
		var s variant.Store
		if target == variant.StorePath() {
			if data, err = expandVariantHomes(data); err != nil {
				return ApplyAction{Path: f.Path, Action: Failed, Err: err}
			}
			err = toml.Unmarshal(data, &s)
		} else {
			s, err = variant.ParseAccountsFile(data)
		}
		if err != nil {
			return ApplyAction{Path: f.Path, Action: Failed, Err: err}
		}
		var reason string
		if variants, reason, err = reviewVariants(s); err != nil {
			return ApplyAction{Path: f.Path, Action: Failed, Err: err}
		}
		if reason != "" && !opts.Force {
			return ApplyAction{Path: f.Path, Action: SkippedUnsafe, Err: errors.New(reason), Variants: variants}
		}
	}

	act := ApplyAction{Path: f.Path, Action: Written, Commands: commands, Variants: variants, Allows: allowRules(l, target, data)}
	write := func() error {
		existing, statErr := os.ReadFile(target)
		switch {
		case statErr == nil && bytes.Equal(existing, data):
			act = ApplyAction{Path: f.Path, Action: Unchanged}
			return nil
		case statErr == nil && !opts.Force:
			act = ApplyAction{Path: f.Path, Action: SkippedExists}
			return nil
		case statErr != nil && !os.IsNotExist(statErr):
			return statErr
		}
		if opts.DryRun {
			return nil
		}
		if statErr == nil {
			saved, err := store.Backup(l.BackupsDir(), target)
			if err != nil {
				return err
			}
			act.Backup = saved
		}
		return store.WriteFileAtomic(target, data, mode(f))
	}
	// A profile added between this read and the write would be lost, so both happen under the lock.
	if !opts.DryRun && (target == variant.StorePath() || target == variant.LegacyAccountsPath()) {
		err = variant.Locked(write)
	} else {
		err = write()
	}
	if err != nil {
		return ApplyAction{Path: f.Path, Action: Failed, Err: err}
	}
	return act
}

func allowRules(l store.Layout, target string, data []byte) []string {
	if target != l.HookPolicyPath() {
		return nil
	}
	policy, err := hooks.Parse(data)
	if err != nil {
		return nil // validateContent refused it
	}
	var out []string
	for _, r := range policy.Rules {
		if r.Decision == hooks.Allow {
			out = append(out, r.ID+": "+strings.Join(r.Match, ", "))
		}
	}
	return out
}

// validateContent refuses a store file that swrm would not load, so a bundle
// cannot leave the store unreadable. For servers.toml it also returns every
// command the servers would run.
func validateContent(l store.Layout, target string, data []byte) ([]string, error) {
	switch target {
	case l.ManifestPath():
		if _, err := store.ParseManifest(data); err != nil {
			return nil, fmt.Errorf("not a valid manifest: %w", err)
		}
	case variant.StorePath():
		if err := variant.ValidateFile(data); err != nil {
			return nil, err
		}
	case variant.LegacyAccountsPath():
		if err := variant.ValidateAccountsFile(data); err != nil {
			return nil, err
		}
	case l.HookPolicyPath():
		if _, err := hooks.Parse(data); err != nil {
			return nil, fmt.Errorf("not a valid policy: %w", err)
		}
	case l.ModelsFile():
		if _, err := store.ParseModels(data, adapter.All()); err != nil {
			return nil, fmt.Errorf("not a valid model list: %w", err)
		}
	case l.MCPFile():
		defs, err := store.ParseMCPDefs(data)
		if err != nil {
			return nil, fmt.Errorf("not a valid MCP server list: %w", err)
		}
		names := make([]string, 0, len(defs.Servers))
		for name := range defs.Servers {
			names = append(names, name)
		}
		sort.Strings(names)
		var commands []string
		for _, name := range names {
			def := defs.Servers[name]
			if err := store.ValidateMCPDef(name, def); err != nil {
				return nil, err
			}
			if def.Command != "" {
				commands = append(commands, name+": "+strings.Join(append([]string{def.Command}, def.Args...), " "))
			}
		}
		return commands, nil
	}
	return nil, nil
}

// expandVariantHomes rewrites a "~/x" home to the importing user's home; launch
// uses a home verbatim, so a literal ~ would land relative to the cwd.
func expandVariantHomes(data []byte) ([]byte, error) {
	var s variant.Store
	if err := toml.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	changed := false
	for i, v := range s.Variants {
		rest, ok := strings.CutPrefix(v.Home, "~")
		if !ok || (rest != "" && rest[0] != '/') {
			continue
		}
		home, err := config.UserHome()
		if err != nil {
			return nil, err
		}
		s.Variants[i].Home = filepath.Join(home, rest)
		changed = true
	}
	if !changed {
		return data, nil
	}
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(s); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// reviewVariants describes every variant and project binding of a variants or
// legacy accounts file and names the first thing an import must not apply
// silently: a default variant (it silently redirects every launch), a home
// outside the importing user's home, or a project binding (it picks the
// variant for every launch under its directory).
func reviewVariants(s variant.Store) (lines []string, reason string, err error) {
	userHome, err := config.UserHome()
	if err != nil {
		return nil, "", err
	}
	userHome = filepath.Clean(userHome)
	for _, v := range s.Variants {
		line := v.CLI + "@" + v.Name
		if v.Default {
			line += "  default"
			if reason == "" {
				reason = line + " would become the default"
			}
		}
		if v.Home != "" {
			line += "  home=" + v.Home
			h := v.Home
			if rest, ok := strings.CutPrefix(h, "~"); ok && (rest == "" || rest[0] == '/') {
				h = userHome + rest
			}
			if reason == "" && !within(filepath.Clean(h), userHome) {
				reason = line + " has a home outside " + userHome
			}
		}
		if len(v.Env) > 0 {
			env := make([]string, len(v.Env))
			for i, kv := range v.Env {
				env[i] = MaskEnv(kv)
			}
			line += "  env=" + strings.Join(env, " ")
		}
		lines = append(lines, line)
	}
	dirs := make([]string, 0, len(s.Projects))
	for dir := range s.Projects {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		clis := make([]string, 0, len(s.Projects[dir]))
		for cli := range s.Projects[dir] {
			clis = append(clis, cli)
		}
		sort.Strings(clis)
		for _, cli := range clis {
			line := cli + "@" + s.Projects[dir][cli] + "  project=" + dir
			if reason == "" {
				reason = line + " would pick the profile for every launch under " + dir
			}
			lines = append(lines, line)
		}
	}
	if reason != "" {
		reason += " (--force applies it)"
	}
	return lines, reason, nil
}

// within reports whether p is root or below it.
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

// mode keeps the executable bit and nothing else, and never writes a
// world-readable accounts.toml or variants.toml — those are 0600 by policy wherever it is
// written.
func mode(f File) fs.FileMode {
	perm := 0o644 | f.Mode.Perm()&0o100
	if strings.HasSuffix(f.Path, "accounts.toml") || strings.HasSuffix(f.Path, "variants.toml") || strings.HasSuffix(f.Path, "servers.toml") {
		return 0o600
	}
	return perm
}

// allowedTarget is the allowlist Collect reads from: the single store files
// and the skills, commands, agents and memory trees, nothing else under the
// config home.
func allowedTarget(l store.Layout, target string) bool {
	for _, p := range []string{l.ManifestPath(), l.RulesFile(), l.MCPFile(), l.HookPolicyPath(), l.ModelsFile(), variant.LegacyAccountsPath(), variant.StorePath()} {
		if target == p {
			return true
		}
	}
	for _, dir := range []string{l.SkillsDir(), l.CommandsDir(), l.AgentsDir(), l.MemoryDir()} {
		if strings.HasPrefix(target, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// containedTarget re-checks allowedTarget after symlinks: a skill directory
// that is a link out of the store would otherwise carry a lexically fine path
// anywhere on disk. The target's parent is resolved through its deepest
// existing ancestor, since an import creates the directories below it, and a
// target that is itself a symlink must resolve inside the store too, because
// the write follows it.
func containedTarget(l store.Layout, target string) error {
	parent, err := resolveExisting(filepath.Dir(target))
	if err != nil {
		return err
	}
	root, err := containingRoot(l, target, parent)
	if err != nil {
		return err
	}
	st, err := os.Lstat(target)
	if err != nil || st.Mode()&fs.ModeSymlink == 0 {
		return nil
	}
	dest, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("%q is a symlink whose target is unavailable: %w", target, err)
	}
	if !within(dest, root) {
		return fmt.Errorf("%q is a symlink out of the store", target)
	}
	return nil
}

// containingRoot checks the resolved parent of target against the store
// location target belongs to, and returns that location resolved.
func containingRoot(l store.Layout, target, parent string) (string, error) {
	for _, p := range []string{l.ManifestPath(), l.RulesFile(), l.MCPFile(), l.HookPolicyPath(), l.ModelsFile(), variant.LegacyAccountsPath(), variant.StorePath()} {
		if target != p {
			continue
		}
		want, err := resolveExisting(filepath.Dir(p))
		if err != nil {
			return "", err
		}
		if parent != want {
			return "", fmt.Errorf("%q resolves outside the store through a symlink", target)
		}
		top := l.Root
		if p == variant.LegacyAccountsPath() || p == variant.StorePath() {
			top = config.Home()
		}
		return resolveExisting(top)
	}
	for _, dir := range []string{l.SkillsDir(), l.CommandsDir(), l.AgentsDir(), l.MemoryDir()} {
		if !strings.HasPrefix(target, dir+string(filepath.Separator)) {
			continue
		}
		root, err := resolveExisting(dir)
		if err != nil {
			return "", err
		}
		if !within(parent, root) {
			return "", fmt.Errorf("%q resolves outside the store through a symlink", target)
		}
		return root, nil
	}
	return "", fmt.Errorf("%q is not a path a bundle may write", target)
}

// resolveExisting evaluates symlinks in the deepest part of p that exists and
// appends the rest unchanged.
func resolveExisting(p string) (string, error) {
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", err
		}
		tail = append(tail, filepath.Base(p))
		p = parent
	}
}

// targetPath resolves a validated bundle path against the config home. Read
// already rejected traversal, absolute and unclean paths; this re-checks
// because a caller can build a Bundle without going through Read.
func targetPath(home, bundled string) (string, error) {
	rel := strings.TrimPrefix(bundled, prefixSwrm)
	if rel == bundled {
		return "", fmt.Errorf("%q is not a canonical store path", bundled)
	}
	if rel == "" || filepath.IsAbs(rel) || rel != filepath.ToSlash(filepath.Clean(rel)) {
		return "", fmt.Errorf("unsafe bundle path %q", bundled)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", fmt.Errorf("unsafe bundle path %q", bundled)
		}
	}
	return filepath.Join(home, filepath.FromSlash(rel)), nil
}

// pruneSkills removes store skills absent from the bundle. Opt-in only.
func pruneSkills(l store.Layout, b Bundle, dryRun bool) ([]ApplyAction, error) {
	keep := map[string]struct{}{}
	for _, f := range b.Files {
		if name, ok := skillName(f.Path); ok {
			keep[name] = struct{}{}
		}
	}
	entries, err := os.ReadDir(l.SkillsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []ApplyAction
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, ok := keep[e.Name()]; ok {
			continue
		}
		act := ApplyAction{Path: "store/skills/" + e.Name(), Action: Pruned}
		if !dryRun {
			if _, err := l.RemoveSkill(e.Name()); err != nil {
				act = ApplyAction{Path: act.Path, Action: Failed, Err: err}
			}
		}
		out = append(out, act)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// skillName extracts the skill directory from "swrm/store/skills/<name>/…".
func skillName(bundled string) (string, bool) {
	const prefix = prefixSwrm + "store/skills/"
	if !strings.HasPrefix(bundled, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(bundled, prefix)
	name, _, ok := strings.Cut(rest, "/")
	if !ok || name == "" {
		return "", false
	}
	return name, true
}

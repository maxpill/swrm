// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// Adoptable is something a CLI has that the store does not. Adopting it
// copies it into the store, after which every other CLI gets it too.
type Adoptable struct {
	Kind string // "skill", "mcp", "command" or "agent"
	CLI  string
	Name string
	Path string // where it lives today (a skill's symlink resolved)
	// entry is the skill's own name in the CLI's dir, before resolving. Only a
	// real directory there is ever converted into a store link: a symlink points
	// at the user's own copy, and replacing its target would clobber that.
	entry string
	// alsoIn names the other CLIs that already have this item. Adopting it
	// once covers all of them.
	alsoIn []string
	// def carries a discovered MCP server so adoption doesn't re-read and
	// re-parse the CLI's config.
	def MCPDef
	// Skip is why a found item is reported but never adopted.
	Skip string
	// content is a command's or agent's store form; lossless says the CLI's
	// copy is exactly what swrm would write back there.
	content  string
	lossless bool
	// keep leaves the CLI's own copy in place: the item is switched off there,
	// so the forward pass would not put it back.
	keep bool
	// origin is the item a file with swrm's marker was renamed or copied from.
	origin string
	// dropped are an agent's settings the store form leaves out (tools,
	// permissions, sandbox, model), so the other CLIs get it without them.
	dropped []string
}

func (a Adoptable) String() string { return a.CLI + ":" + a.Kind + ":" + a.Name }

// respectToggle keeps the CLI's copy of an item the manifest disables there.
func (a Adoptable) respectToggle(m *Manifest) Adoptable {
	id, _, _ := strings.Cut(a.CLI, "@")
	if !m.section(a.Kind).Enabled(id, a.Name) {
		a.keep, a.lossless = true, false
	}
	return a
}

// Where names every CLI the item was found in.
func (a Adoptable) Where() string {
	if len(a.alsoIn) == 0 {
		return a.CLI
	}
	return a.CLI + ", " + strings.Join(a.alsoIn, ", ")
}

// Discover reports what one CLI holds locally that the store has never seen.
// Read-only: nothing is written and nothing in the CLI's config is touched.
func (l Layout) Discover(cliID string, t adapter.ConfigTargets) []Adoptable {
	return l.discover(cliID, t, "")
}

// discover is Discover with one store item ("kind:name") taken as absent.
func (l Layout) discover(cliID string, t adapter.ConfigTargets, without string) []Adoptable {
	not := func(kind string, names []string) []string {
		return slices.DeleteFunc(names, func(n string) bool { return kind+":"+n == without })
	}
	var found []Adoptable
	skills, _ := l.Skills()
	skills = not("skill", skills)
	for _, dir := range append([]string{t.SkillsDir}, t.LegacySkillsDirs...) {
		found = append(found, l.discoverSkills(cliID, dir, skills)...)
	}
	if defs, err := l.LoadMCPDefs(); err == nil {
		maps.DeleteFunc(defs.Servers, func(n string, _ MCPDef) bool { return "mcp:"+n == without })
		found = append(found, l.discoverMCP(cliID, t.MCP, defs)...)
	}
	// Read only once a file with swrm's marker sits under a name of its own.
	baseline := func(kind, dir string) func() map[string]LockItem {
		return sync.OnceValue(func() map[string]LockItem {
			id, _, _ := strings.Cut(cliID, "@")
			lock, err := LoadLock(l.LockPath())
			if err != nil {
				return nil
			}
			return lock.Baseline(id, kind, dir)
		})
	}
	if f, ok := commandFormat(t.Commands); ok {
		have, _ := l.Commands()
		found = append(found, l.discoverItems(cliID, f, func(name, src string) (string, bool) {
			return canonicalCommand(t.Commands.Format, name, src)
		}, not("command", have), baseline("commands", f.dir))...)
	}
	if f, ok := agentFormat(t.Agents); ok {
		have, _ := l.Agents()
		found = append(found, l.discoverItems(cliID, f, func(name, src string) (string, bool) {
			return canonicalAgent(t.Agents.Format, name, src)
		}, not("agent", have), baseline("agents", f.dir))...)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].String() < found[j].String() })
	return found
}

// A skill bigger than this is a repo or build output, not instructions:
// adopting it would copy it into the store, every CLI and every bundle.
const (
	maxSkillFiles = 500
	maxSkillBytes = 5 << 20
)

// discoverSkills finds skill dirs that are not swrm symlinks. A name the
// store already has is not adoptable — the store's copy wins, and SyncSkills
// already reports the collision as skipped-foreign.
func (l Layout) discoverSkills(cliID, dir string, inStore []string) []Adoptable {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []Adoptable
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if owned, _ := l.ownsLink(full); owned {
			continue
		}
		if slices.Contains(inStore, e.Name()) {
			if st, err := os.Lstat(full); err == nil && st.IsDir() && !isSameSkillDir(full, l.SkillDir(e.Name())) {
				found = append(found, Adoptable{Kind: "skill", CLI: cliID, Name: e.Name(), Path: full, entry: full,
					Skip: "a local edit of the store's skill, not shared — `swrm sync --reconcile` replaces it with the store's copy (backed up first)"})
			}
			continue
		}
		// Follow symlinks: a skill can legitimately be a link to somewhere
		// else on disk, just not into the store.
		resolved, err := filepath.EvalSymlinks(full)
		if err != nil {
			continue
		}
		if st, err := os.Stat(resolved); err != nil || !st.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(resolved, "SKILL.md")); err != nil {
			continue
		}
		if !ValidSkillName(e.Name()) {
			found = append(found, Adoptable{Kind: "skill", CLI: cliID, Name: e.Name(), Path: resolved, entry: full,
				Skip: "not a valid skill name (lowercase letters, digits and hyphens) — rename the directory to share it"})
			continue
		}
		if tooBigSkill(resolved) {
			found = append(found, Adoptable{Kind: "skill", CLI: cliID, Name: e.Name(), Path: resolved, entry: full,
				Skip: fmt.Sprintf("holds over %d files or %d MB, more than a skill needs (a repo or build output?) — trim it to share it", maxSkillFiles, maxSkillBytes>>20)})
			continue
		}
		found = append(found, Adoptable{Kind: "skill", CLI: cliID, Name: e.Name(), Path: resolved, entry: full})
	}
	return found
}

// tooBigSkill walks dir without following links, as adoption copies it, and
// stops at the first limit crossed.
func tooBigSkill(dir string) bool {
	files, size := 0, int64(0)
	errTooBig := errors.New("too big")
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
		if files > maxSkillFiles || size > maxSkillBytes {
			return errTooBig
		}
		return nil
	})
	return errors.Is(err, errTooBig)
}

// discoverMCP finds MCP servers configured in a CLI but absent from the
// store. Entries swrm wrote are recognised and skipped.
func (l Layout) discoverMCP(cliID string, spec adapter.MCPConfigSpec, defs *MCPDefs) []Adoptable {
	if spec.Path == "" {
		return nil
	}
	var servers map[string]MCPDef
	var unmodelled map[string]string
	switch spec.Format {
	case adapter.MCPJSONServers, adapter.MCPClaudeCodeJSON, adapter.MCPOpenCodeJSON:
		servers, unmodelled = foreignJSONServers(spec)
	case adapter.MCPTOMLTable:
		servers, unmodelled = l.foreignTOMLServers(spec)
	}
	var found []Adoptable
	for name, def := range servers {
		if _, ok := defs.Servers[name]; ok {
			continue
		}
		if def.Command == "" && def.URL == "" && unmodelled[name] != legacyURLReason {
			// Nothing was understood well enough to run later. Adopting this
			// would put an unrunnable server in the store and materialize it
			// into every other CLI.
			continue
		}
		if !ValidMCPName(name) {
			found = append(found, Adoptable{Kind: "mcp", CLI: cliID, Name: name, Path: spec.Path,
				Skip: "not a valid server name (lowercase letters, digits, dots, hyphens and underscores) — rename it to share it"})
			continue
		}
		if why := unmodelled[name]; why != "" {
			found = append(found, Adoptable{Kind: "mcp", CLI: cliID, Name: name, Path: spec.Path, Skip: why})
			continue
		}
		found = append(found, Adoptable{
			Kind: "mcp", CLI: cliID, Name: name, Path: spec.Path, def: def,
		})
	}
	// A table swrm could not decode has no def, only a reason.
	for _, name := range slices.Sorted(maps.Keys(unmodelled)) {
		if _, has := servers[name]; has {
			continue
		}
		if _, ok := defs.Servers[name]; !ok && ValidMCPName(name) {
			found = append(found, Adoptable{Kind: "mcp", CLI: cliID, Name: name, Path: spec.Path, Skip: unmodelled[name]})
		}
	}
	return found
}

const legacyURLReason = "uses the legacy serverUrl key, which swrm does not read — rename it to url to share it"

const unmodelledReason = "carries settings the store cannot reproduce (extra keys, headers or literal env values) — adopting it would lose them"

// foreignJSONServers reads the entries swrm did not write. A disabled entry is
// left out entirely: adopting it would switch it on in every CLI. An entry
// holding something the store cannot reproduce comes back in unmodelled, with
// why, and is never adopted.
func foreignJSONServers(spec adapter.MCPConfigSpec) (out map[string]MCPDef, unmodelled map[string]string) {
	data, err := os.ReadFile(spec.Path)
	if err != nil {
		return nil, nil
	}
	var doc map[string]any
	if readJSON(data, &doc) != nil {
		return nil, nil
	}
	raw, _ := doc[spec.ServersKey].(map[string]any)
	out, unmodelled = map[string]MCPDef{}, map[string]string{}
	for name, v := range raw {
		entry, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if managed, _ := entry["_swrm_managed"].(bool); managed {
			continue
		}
		if entry["disabled"] == true || entry["enabled"] == false {
			continue
		}
		def := mcpDefFromJSON(entry)
		out[name] = def
		if !foreignMatchesStore(entry, def) {
			unmodelled[name] = unmodelledReason
		}
		if _, legacy := entry["serverUrl"]; legacy && def.URL == "" && def.Command == "" {
			unmodelled[name] = legacyURLReason
		}
	}
	return out, unmodelled
}

func mcpDefFromJSON(entry map[string]any) MCPDef {
	def := MCPDef{}
	def.URL, _ = entry["url"].(string)
	switch cmd := entry["command"].(type) {
	case string:
		def.Command = cmd
		def.Args = stringSlice(entry["args"])
	case []any:
		// OpenCode writes one argv array instead of command plus args.
		if argv := stringSlice(cmd); len(argv) > 0 {
			def.Command, def.Args = argv[0], argv[1:]
		}
	}
	// Only variable NAMES travel into the store; values stay in the CLI's
	// own config and in the shell. OpenCode's key is "environment" and its
	// values are already "{env:VAR}" references rather than secrets.
	for _, key := range []string{"env", "environment"} {
		env, ok := entry[key].(map[string]any)
		if !ok {
			continue
		}
		for k := range env {
			def.Env = append(def.Env, k)
		}
	}
	slices.Sort(def.Env)
	def.Env = slices.Compact(def.Env)
	// A bearer token referenced by name is the remote server's first env var.
	headers, _ := entry["headers"].(map[string]any)
	auth, _ := headers["Authorization"].(string)
	if token, ok := strings.CutPrefix(auth, "Bearer "); ok && def.URL != "" {
		if name := envRefName(token); name != "" && !slices.Contains(def.Env, name) {
			def.Env = append([]string{name}, def.Env...)
		}
	}
	return def
}

// envRefName returns NAME from "${NAME}", "{env:NAME}" or "${env:NAME}".
func envRefName(s string) string {
	for _, f := range [][2]string{{"${env:", "}"}, {"${", "}"}, {"{env:", "}"}} {
		if name, ok := strings.CutPrefix(s, f[0]); ok {
			if name, ok := strings.CutSuffix(name, f[1]); ok && ValidEnvName(name) {
				return name
			}
		}
	}
	return ""
}

func stringSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// foreignTOMLServers reads Codex's mcp_servers tables from outside swrm's
// managed block — everything inside it swrm wrote.
func (l Layout) foreignTOMLServers(spec adapter.MCPConfigSpec) (servers map[string]MCPDef, unmodelled map[string]string) {
	_, content, err := l.codexConfig(spec)
	if err != nil {
		return nil, nil
	}
	outside := stripBlock(content, TOMLMarkers)
	servers, bad, perr := parseTOMLServersEach(outside)
	if perr != nil {
		return nil, nil
	}
	var doc map[string]any
	if toml.Unmarshal([]byte(outside), &doc) != nil {
		return servers, nil
	}
	raw, _ := doc["mcp_servers"].(map[string]any)
	unmodelled = map[string]string{}
	for name := range bad {
		unmodelled[name] = unmodelledReason
	}
	for name, v := range raw {
		table, _ := v.(map[string]any)
		if table["enabled"] == false {
			delete(servers, name)
			continue
		}
		if !tomlTableModelled(table) {
			unmodelled[name] = unmodelledReason
		}
	}
	return servers, unmodelled
}

// tomlTableModelled reports whether a hand-written server table holds only
// what the store reproduces. An env table is fine when every value is a
// reference to the shell's variable, not a literal.
func tomlTableModelled(table map[string]any) bool {
	for k, v := range table {
		switch k {
		case "command", "args", "url", "env_vars", "bearer_token_env_var", "enabled":
		case "env":
			env, _ := v.(map[string]any)
			for n, val := range env {
				if s, _ := val.(string); !isEnvRef(n, s) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// parseTOMLServers reads Codex's mcp_servers tables. A bearer token's name
// comes first, matching the store's convention for remote servers.
func parseTOMLServers(content string) (map[string]MCPDef, error) {
	out, _, err := parseTOMLServersEach(content)
	return out, err
}

// parseTOMLServersEach decodes each server on its own: one table in a shape
// swrm does not know (an `env_vars` entry that is a table) must not hide the
// others. bad names the tables that could not be decoded; err is a document
// that does not parse at all.
func parseTOMLServersEach(content string) (out map[string]MCPDef, bad map[string]error, err error) {
	var doc struct {
		Servers map[string]toml.Primitive `toml:"mcp_servers"`
	}
	md, err := toml.Decode(content, &doc)
	if err != nil {
		return nil, nil, err
	}
	out, bad = map[string]MCPDef{}, map[string]error{}
	for name, prim := range doc.Servers {
		var s struct {
			Command           string            `toml:"command"`
			Args              []string          `toml:"args"`
			URL               string            `toml:"url"`
			EnvVars           []string          `toml:"env_vars"`
			BearerTokenEnvVar string            `toml:"bearer_token_env_var"`
			Env               map[string]string `toml:"env"`
		}
		if err := md.PrimitiveDecode(prim, &s); err != nil {
			bad[name] = err
			continue
		}
		def := MCPDef{Command: s.Command, Args: s.Args, URL: s.URL}
		def.Env = append(def.Env, s.EnvVars...)
		for k := range s.Env {
			def.Env = append(def.Env, k)
		}
		sort.Strings(def.Env)
		def.Env = slices.Compact(def.Env)
		if s.BearerTokenEnvVar != "" {
			def.Env = slices.DeleteFunc(def.Env, func(e string) bool { return e == s.BearerTokenEnvVar })
			def.Env = append([]string{s.BearerTokenEnvVar}, def.Env...)
		}
		out[name] = def
	}
	return out, bad, nil
}

// Adopt copies discovered items into the store. Skills are copied, never
// moved or linked: the store must hold the content, or a later sync would
// point every other CLI at one CLI's directory. A skill that cannot be copied
// is an error for that item only; the servers are still saved, and only what
// reached the store is returned.
func (l Layout) Adopt(items []Adoptable) ([]Adoptable, error) {
	if len(items) == 0 {
		return nil, nil
	}
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return nil, err
	}
	m, err := LoadManifest(l.ManifestPath())
	if err != nil {
		return nil, err
	}
	var adopted, mcpAdopted []Adoptable
	var errs []error
	for _, it := range items {
		if it.Skip != "" {
			continue
		}
		it = it.respectToggle(m)
		switch it.Kind {
		case "skill":
			dst := filepath.Join(l.SkillsDir(), it.Name)
			if err := l.ensureStoreSkill(it, dst); err != nil {
				errs = append(errs, fmt.Errorf("skill %s: %w", it.Name, err))
				continue
			}
			// In the store either way: a failed link is reported, not undone.
			adopted = append(adopted, it)
			if err := l.linkAdoptedEntry(it, dst); err != nil {
				errs = append(errs, fmt.Errorf("skill %s: %w", it.Name, err))
			}
		case "command", "agent":
			if err := l.adoptItem(it); err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", it.Kind, it.Name, err))
				continue
			}
			adopted = append(adopted, it)
		case "mcp":
			if _, ok := defs.Servers[it.Name]; ok {
				continue
			}
			defs.Servers[it.Name] = it.def
			mcpAdopted = append(mcpAdopted, it)
		}
	}
	if len(mcpAdopted) > 0 {
		if err := defs.Save(l); err != nil {
			errs = append(errs, err)
		} else {
			adopted = append(adopted, mcpAdopted...)
		}
	}
	return adopted, errors.Join(errs...)
}

// ensureStoreSkill makes dst a usable store skill: copied when absent, and a
// real directory without a SKILL.md (a stub) is moved to backups first. A link
// or anything else already there is never replaced.
func (l Layout) ensureStoreSkill(it Adoptable, dst string) error {
	st, err := os.Lstat(dst)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return err
	case !st.IsDir() && st.Mode()&os.ModeSymlink == 0:
		return fmt.Errorf("%s is not a skill directory", dst)
	default:
		if _, err := os.Stat(filepath.Join(dst, "SKILL.md")); err == nil {
			return nil
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("the store's %s is a link whose SKILL.md cannot be read", dst)
		}
		if _, err := backup(l.BackupsDir(), dst); err != nil {
			return err
		}
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	return l.copySkillAtomic(it.Path, dst)
}

// copySkillAtomic copies into a temp dir beside the store and renames it into
// place, so a failed copy never leaves a half-skill a sync would then link.
func (l Layout) copySkillAtomic(src, dst string) error {
	tmp, err := os.MkdirTemp(l.Root, ".adopt-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	staged := filepath.Join(tmp, filepath.Base(dst))
	if err := copyDir(src, staged); err != nil {
		return err
	}
	return os.Rename(staged, dst)
}

// linkAdoptedEntry replaces the CLI's real skill directory with a link to the
// store copy, after backing it up. A symlinked entry is left alone.
func (l Layout) linkAdoptedEntry(it Adoptable, dst string) error {
	st, err := os.Lstat(it.entry)
	if err != nil || !st.IsDir() || it.keep {
		return nil
	}
	if _, err := backup(l.BackupsDir(), it.entry); err != nil {
		return err
	}
	if err := os.RemoveAll(it.entry); err != nil {
		return err
	}
	return os.Symlink(dst, it.entry)
}

// SameFile reports whether two paths resolve to the same file. Rules targets
// are routinely symlinked together (~/.codex/AGENTS.md → ~/.claude/CLAUDE.md),
// and writing a managed block through each link would stack copies of the
// canonical rules inside one file.
func SameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		// A link whose target is temporarily missing still names that target.
		return linkTarget(a) == linkTarget(b)
	}
	return os.SameFile(sa, sb)
}

// linkTarget is the cleaned Readlink target of a symlink, else the path itself.
func linkTarget(p string) string {
	dest, err := os.Readlink(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(p), dest)
	}
	return filepath.Clean(dest)
}

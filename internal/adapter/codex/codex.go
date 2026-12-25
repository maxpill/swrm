// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package codex integrates OpenAI Codex CLI (~/.codex).
package codex

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

type Adapter struct {
	// Home is the Codex config home (default ~/.codex); injectable for tests.
	Home string
	// otherHome is the default or CODEX_HOME home that is not Home.
	otherHome string
}

func New() *Adapter {
	h, _ := config.UserHome()
	home, other := adapter.EnvHome(os.Getenv("CODEX_HOME"), filepath.Join(h, ".codex"), variant.ProfileHomes("codex")...)
	return &Adapter{Home: home, otherHome: other}
}

func (a *Adapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "codex", DisplayName: "Codex CLI", Binary: "codex"}
}

func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{
		LocalSessionEnumeration: true,
		IncrementalScan:         true,
		ResumableScan:           true,
		IndexableTranscript:     true,
		StructuredTranscript:    true,
		ResumeByID:              true,
		ResumeLatest:            true,
		Fork:                    true,
		Delete:                  true,
	}
}

func (a *Adapter) binary() (string, bool) {
	if p, err := exec.LookPath("codex"); err == nil {
		return p, true
	}
	return "codex", false
}

func (a *Adapter) Detect(ctx context.Context) (adapter.Detection, error) {
	bin, ok := a.binary()
	d := adapter.Detection{Installed: ok, BinaryPath: bin, ConfigHome: a.Home}
	if !ok {
		return d, nil
	}
	out, err := adapter.VersionOutput(ctx, bin)
	if err == nil {
		d.Version = strings.TrimSpace(string(out))
	}
	return d, nil
}

func (a *Adapter) ListSessions(ctx context.Context, opts adapter.ListOpts) ([]adapter.Session, error) {
	homes := []string{a.Home}
	if a.otherHome != "" {
		homes = append(homes, a.otherHome)
	}
	accounts := map[string]string{}
	var files []string
	var kept []adapter.Session
	var errs []error
	store, loadErr := variant.Load()
	if loadErr != nil {
		errs = append(errs, loadErr)
		kept = append(kept, adapter.KnownOutside(opts.Known, "codex", homes)...)
	} else {
		for _, p := range store.ForCLI("codex") {
			if p.Home == "" {
				continue
			}
			accounts[p.Home] = p.Name
			if !slices.Contains(homes, p.Home) {
				homes = append(homes, p.Home)
			}
		}
	}
	for _, h := range homes {
		matched, unreadable, err := rolloutFiles(h)
		if err != nil {
			errs = append(errs, err)
			kept = append(kept, adapter.KnownUnder(opts.Known, "codex", filepath.Join(h, "sessions"))...)
			continue
		}
		for _, u := range unreadable {
			errs = append(errs, u)
			kept = append(kept, adapter.KnownUnder(opts.Known, "codex", u.dir)...)
		}
		files = append(files, matched...)
	}
	sessions, err := adapter.ScanFiles(ctx, files, opts.Known,
		func(f string, st os.FileInfo, fp string) (adapter.Session, bool) {
			prev, _ := opts.Sources.Get(f)
			meta, state, scanErr := resumeRollout(ctx, f, st, prev, opts.Sources.Keeps(st.Size()))
			switch {
			case state != nil:
				opts.Sources.Put(f, *state)
			case scanErr == nil:
				opts.Sources.Drop(f)
			}
			if scanErr != nil && !meta.real {
				// Unreadable now, not gone: keep what we knew and retry next scan.
				if known, ok := opts.Known[f]; ok {
					known.Fingerprint = ""
					return known, true
				}
			}
			if meta.id == "" || meta.subagent || !meta.real {
				return adapter.Session{}, false
			}
			if scanErr != nil {
				fp = ""
			}
			last := meta.last
			if last.IsZero() {
				last = st.ModTime()
			}
			return adapter.Session{
				CLI:   "codex",
				ID:    meta.id,
				Cwd:   meta.cwd,
				Title: meta.title,
				// meta.model, never meta.provider: "openai" is not a model, and
				// a blank column beats a wrong one.
				Model:        meta.model,
				Branch:       meta.branch,
				CreatedAt:    meta.created,
				LastActiveAt: last,
				MessageCount: meta.messages,
				SourcePath:   f,
				Fingerprint:  fp,
			}, true
		})
	if err != nil {
		return nil, err
	}
	opts.Sources.Keep(files...)
	sessions = append(sessions, kept...)
	have := map[string]bool{}
	for _, f := range files {
		have[idFromFilename(f)] = true
	}
	for _, s := range sessions {
		have[s.ID] = true
	}
	states := stateDBs{}
	defer states.close()
	for _, h := range homes {
		threads, err := threadSessions(ctx, h, states, opts.Known, have)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			errs = append(errs, err)
			threads = knownThreads(opts.Known, h)
		}
		for _, s := range threads {
			if !have[s.ID] {
				have[s.ID] = true
				sessions = append(sessions, s)
			}
		}
	}
	// Applied to cached sessions too: a rename appends to session_index.jsonl
	// or updates state_5.sqlite and leaves the rollout's fingerprint alone.
	names := threadNames(ctx, homes, states)
	for i := range sessions {
		if t, ok := names[sessions[i].ID]; ok {
			sessions[i].Title = t
		}
	}
	if loadErr == nil {
		adapter.StampAccounts(sessions, accounts)
	}
	return adapter.FinishList(sessions, opts), adapter.Partial(errs)
}

// rolloutFiles lists sessions/YYYY/MM/DD/rollout-<timestamp>-<uuid>.jsonl under
// a Codex home. It walks rather than globbing: the home is a user path, and a
// glob reads "[" or "*" in it as a pattern and silently matches nothing. A home
// with no sessions dir has no sessions; an unreadable subdirectory is returned
// so its known sessions are carried rather than merged away.
func rolloutFiles(home string) ([]string, []*unreadableDir, error) {
	root := filepath.Join(home, "sessions")
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	var files []string
	var unreadable []*unreadableDir
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path != root && d != nil && d.IsDir() {
				unreadable = append(unreadable, &unreadableDir{dir: path, err: err})
				return fs.SkipDir
			}
			return err
		}
		if d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if rel, err := filepath.Rel(root, path); err == nil && strings.Count(rel, string(filepath.Separator)) == 3 {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(files)
	return files, unreadable, nil
}

type unreadableDir struct {
	dir string
	err error
}

func (e *unreadableDir) Error() string { return e.err.Error() }
func (e *unreadableDir) Unwrap() error { return e.err }

func (a *Adapter) Preview(ctx context.Context, s adapter.Session, maxTurns int) (string, error) {
	msgs, err := a.Messages(ctx, s)
	if err != nil {
		return "", err
	}
	return adapter.FormatLastAIOutput(msgs), nil
}

func (a *Adapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	if _, ok := historyDB(s); ok {
		return process.Spec{}, errNoRollout
	}
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"resume", s.ID}, Dir: s.Cwd}, nil
}

func (a *Adapter) ResumeLatestCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"resume", "--last"}, Dir: cwd}, nil
}

func (a *Adapter) LaunchCommand(cwd string, extraArgs []string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: extraArgs, Dir: cwd}, nil
}

func (a *Adapter) InitialPromptArgs(prompt string) ([]string, error) {
	// A leading "-" would parse as a flag; clap ends options at "--".
	if strings.HasPrefix(prompt, "-") {
		return []string{"--", prompt}, nil
	}
	return []string{prompt}, nil
}

func (a *Adapter) AddDirArgs(dir string) []string { return []string{"--add-dir", dir} }

func (a *Adapter) ForHome(home string) adapter.Adapter {
	c := *a
	c.Home = home
	return &c
}

func (a *Adapter) ConfigTargets() adapter.ConfigTargets {
	// Codex reads user skills from $HOME/.agents/skills; $CODEX_HOME/skills is
	// deprecated and, while still loaded, would show every skill twice.
	userHome := filepath.Dir(a.Home)
	if filepath.Base(a.Home) != ".codex" {
		userHome, _ = config.UserHome()
	}
	return adapter.ConfigTargets{
		SkillsDir:        filepath.Join(userHome, ".agents", "skills"),
		LegacySkillsDirs: []string{filepath.Join(a.Home, "skills")},
		BuiltinSkillsDir: filepath.Join(a.Home, "skills", ".system"),
		RulesFile:        filepath.Join(a.Home, "AGENTS.md"),
		MemoryDir:        filepath.Join(a.Home, "memory-global"),
		LegacyMemoryDirs: []string{filepath.Join(userHome, ".agents", "memory-global")},
		RulesStrategy:    adapter.ManagedBlock,
		MCP: adapter.MCPConfigSpec{
			Path:          filepath.Join(a.Home, "config.toml"),
			Format:        adapter.MCPTOMLTable,
			EnvVarSupport: true,
			ServersKey:    "mcp_servers",
		},
		Hooks: adapter.HooksSpec{
			ConfigPath: filepath.Join(a.Home, "hooks.json"),
			ScriptDir:  filepath.Join(a.Home, "hooks"),
			Contract:   adapter.HooksExitCode,
			Payload:    adapter.HookPayloadPreToolUse,
			Binding: adapter.HookBinding{
				RootKey: "hooks",
				Event:   "PreToolUse",
			},
			// Only SessionStart is verified to behave like Claude's for a plugin hook.
			PluginEvents: []string{"SessionStart"},
			TrustConfig:  filepath.Join(a.Home, "config.toml"),
		},
		Permissions: adapter.PermissionsSpec{Path: filepath.Join(a.Home, "rules", "swrm.rules"), Format: adapter.PermissionsCodex},
		Commands:    adapter.CommandsSpec{Format: adapter.CommandsAsSkills},
		Agents: adapter.AgentsSpec{Dir: filepath.Join(a.Home, "agents"), Format: adapter.AgentsCodexTOML,
			// Every spawned agent without a role runs as "default"; a store agent of that name would replace them all.
			Reserved: []string{"default"}},
		Models: adapter.ModelSpec{
			Path: filepath.Join(a.Home, "config.toml"), Format: adapter.ModelTOML,
			ModelKey: "model", EffortKey: "model_reasoning_effort",
		},
	}
}

func (a *Adapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{
		LoginArgs: []string{"login"},
		Install: &adapter.InstallSpec{
			InstallCmd:    "npm install -g @openai/codex",
			UpdateCmd:     "npm update -g @openai/codex",
			BrewUpdateCmd: "brew upgrade --cask codex",
			DocsURL:       "https://developers.openai.com/codex/cli",
		},
	}
}

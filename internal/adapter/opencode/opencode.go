// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package opencode integrates OpenCode. Current versions keep every session in
// one SQLite database (opencode.db); older ones wrote JSON files under
// storage/, which are still read for sessions the database lacks.
package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

type Adapter struct {
	// DataDir is OpenCode's storage root (default ~/.local/share/opencode).
	DataDir string
	// Bin overrides the resolved binary. Fork and Delete shell out to opencode,
	// and a test that used whatever is on the developer's PATH would ask their
	// real installation about a fixture session — the "works on my machine"
	// trap the e2e fixture exists to avoid. Empty means resolve normally.
	Bin string
	// otherDataDir is the default or XDG_DATA_HOME data dir that is not DataDir.
	otherDataDir string
}

func New() *Adapter {
	h, _ := config.UserHome()
	data, other := adapter.EnvHome(os.Getenv("XDG_DATA_HOME"), filepath.Join(h, ".local", "share"), variant.ProfileHomes("opencode")...)
	a := &Adapter{DataDir: filepath.Join(data, "opencode")}
	if other != "" {
		a.otherDataDir = filepath.Join(other, "opencode")
	}
	return a
}

func (a *Adapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "opencode", DisplayName: "OpenCode", Binary: "opencode"}
}

func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{
		LocalSessionEnumeration: true,
		// Database sessions carry a per-session fingerprint (updated time and
		// message count) under a per-session SourcePath, so Known applies to
		// them as it does to the legacy files.
		IncrementalScan:      true,
		IndexableTranscript:  true,
		StructuredTranscript: true,
		ResumeByID:           true,
		ResumeLatest:         true,
		Fork:                 true,
		Delete:               true,
	}
}

func (a *Adapter) binary() (string, bool) {
	if a.Bin != "" {
		return a.Bin, true
	}
	if p, err := exec.LookPath("opencode"); err == nil {
		return p, true
	}
	home, _ := config.UserHome()
	p := filepath.Join(home, ".local", "bin", "opencode")
	if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
		return p, true
	}
	return "opencode", false
}

func (a *Adapter) Detect(ctx context.Context) (adapter.Detection, error) {
	bin, ok := a.binary()
	d := adapter.Detection{Installed: ok, BinaryPath: bin, ConfigHome: a.DataDir}
	if !ok {
		return d, nil
	}
	out, err := adapter.VersionOutput(ctx, bin)
	if err == nil {
		d.Version = strings.TrimSpace(string(out))
	}
	return d, nil
}

type sessionFile struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
	ParentID  string `json:"parentID"`
	Time      struct {
		Created  int64 `json:"created"`
		Updated  int64 `json:"updated"`
		Archived int64 `json:"archived"`
	} `json:"time"`
}

func (a *Adapter) ListSessions(ctx context.Context, opts adapter.ListOpts) ([]adapter.Session, error) {
	dirs := []string{a.DataDir}
	if a.otherDataDir != "" {
		dirs = append(dirs, a.otherDataDir)
	}
	profiles := map[string]string{}
	var files []string
	var sessions []adapter.Session
	var errs []error
	store, loadErr := variant.Load()
	if loadErr != nil {
		errs = append(errs, loadErr)
		sessions = append(sessions, adapter.KnownOutside(opts.Known, "opencode", dirs)...)
	} else {
		for _, p := range store.ForCLI("opencode") {
			// The variant sets XDG_DATA_HOME=<Home>, and OpenCode appends "opencode".
			if p.Home == "" {
				continue
			}
			dir := filepath.Join(p.Home, "opencode")
			profiles[dir] = p.Name
			if !slices.Contains(dirs, dir) {
				dirs = append(dirs, dir)
			}
		}
	}
	for _, d := range dirs {
		matched, err := adapter.GlobIn(d, "storage", "session", "*", "ses_*.json")
		if err != nil {
			errs = append(errs, err)
			sessions = append(sessions, adapter.KnownUnder(opts.Known, "opencode", filepath.Join(d, "storage"))...)
			continue
		}
		files = append(files, matched...)
	}
	seen := map[string]struct{}{}
	for _, d := range dirs {
		dbPath := filepath.Join(d, "opencode.db")
		dbSessions, err := listDatabase(ctx, dbPath, opts, seen, files)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			errs = append(errs, err)
			for _, s := range opts.Known {
				if p, ok := databaseFile(s); ok && p == dbPath {
					dbSessions = append(dbSessions, s)
				}
			}
		}
		sessions = append(sessions, dbSessions...)
	}
	legacy, err := adapter.ScanFiles(ctx, files, opts.Known,
		func(f string, _ os.FileInfo, fp string) (adapter.Session, bool) {
			data, err := os.ReadFile(f)
			if err != nil {
				// Unreadable now, not gone: keep what we knew and retry next scan.
				known, ok := opts.Known[f]
				known.Fingerprint = ""
				return known, ok
			}
			var sf sessionFile
			if json.Unmarshal(data, &sf) != nil || sf.ID == "" || sf.ParentID != "" || sf.Time.Archived != 0 {
				return adapter.Session{}, false
			}
			dataDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(f))))
			title := storedTitle(sf.Title)
			if title == "" {
				title = a.firstPromptAt(dataDir, sf.ID)
			}
			if title == "" {
				return adapter.Session{}, false // no title and nothing typed — an aborted, empty session
			}
			// The session file's mtime moves on every turn, so the count and
			// model refresh naturally with the fingerprint. Branch is genuinely
			// unavailable: OpenCode records no git information anywhere.
			count, model := a.messageMetaAt(dataDir, sf.ID)
			return adapter.Session{
				CLI:          "opencode",
				ID:           sf.ID,
				Cwd:          sf.Directory,
				Title:        adapter.Truncate(title, 72),
				Model:        model,
				MessageCount: count,
				CreatedAt:    adapter.SaneTime(time.UnixMilli(sf.Time.Created)),
				LastActiveAt: adapter.SaneTime(time.UnixMilli(sf.Time.Updated)),
				SourcePath:   f,
				Fingerprint:  fp,
			}, true
		})
	if err != nil {
		return nil, err
	}
	for _, s := range sessions {
		seen[s.ID] = struct{}{}
	}
	for _, s := range legacy {
		if _, ok := seen[s.ID]; ok {
			continue
		}
		sessions = append(sessions, s)
	}
	if loadErr == nil {
		adapter.StampAccounts(sessions, profiles)
	}
	return adapter.FinishList(sessions, opts), adapter.Partial(errs)
}

// dataDirOf is the OpenCode data directory a session lives in: the database's
// directory, or the root above storage/session/<project>/ for a legacy file.
// Profile sessions live in their own dirs, so a.DataDir alone would read the
// default home's storage for them.
func (a *Adapter) dataDirOf(s adapter.Session) string {
	if root := databaseRoot(s); root != "" {
		return root
	}
	project := filepath.Dir(s.SourcePath)
	if s.SourcePath != "" && filepath.Base(filepath.Dir(project)) == "session" &&
		filepath.Base(filepath.Dir(filepath.Dir(project))) == "storage" {
		return filepath.Dir(filepath.Dir(filepath.Dir(project)))
	}
	return a.DataDir
}

func (a *Adapter) Preview(ctx context.Context, s adapter.Session, maxTurns int) (string, error) {
	msgs, err := a.Messages(ctx, s)
	if err == nil && len(msgs) > 0 {
		return adapter.FormatLastAIOutput(msgs), nil
	}
	return a.preview(a.dataDirOf(s), s.ID, maxTurns)
}

func (a *Adapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"--session", s.ID}, Dir: s.Cwd}, nil
}

func (a *Adapter) ResumeLatestCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"--continue"}, Dir: cwd}, nil
}

func (a *Adapter) LaunchCommand(cwd string, extraArgs []string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: extraArgs, Dir: cwd}, nil
}

func (a *Adapter) configDir() string {
	home, _ := config.UserHome()
	base := filepath.Join(home, ".config")
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		base = x
	}
	return filepath.Join(base, "opencode")
}

func (a *Adapter) InitialPromptArgs(prompt string) ([]string, error) {
	return []string{"--prompt", prompt}, nil
}

func (a *Adapter) ConfigTargets() adapter.ConfigTargets {
	cfg := a.configDir()
	return adapter.ConfigTargets{
		SkillsDir:     filepath.Join(cfg, "skills"),
		MemoryDir:     filepath.Join(cfg, "memory-global"),
		RulesFile:     filepath.Join(cfg, "AGENTS.md"),
		RulesStrategy: adapter.ManagedBlock,
		MCP: adapter.MCPConfigSpec{
			Path:   filepath.Join(cfg, "opencode.json"),
			Format: adapter.MCPOpenCodeJSON,
			// OpenCode resolves "{env:VAR}" itself, so no secret value ever
			// has to be written into the file.
			EnvVarSupport: true,
			ServersKey:    "mcp",
		},
		Commands: adapter.CommandsSpec{Dir: filepath.Join(cfg, "commands"), Format: adapter.CommandsOpenCodeMD},
		Agents: adapter.AgentsSpec{Dir: filepath.Join(cfg, "agents"), Format: adapter.AgentsOpenCodeMD,
			// Built-in primary agents: a subagent file named like one takes its mode away.
			Reserved: []string{"build", "plan", "compaction", "title", "summary"}},
		Hooks:  adapter.HooksSpec{ConfigPath: filepath.Join(cfg, "opencode.json"), Contract: adapter.HooksPermissionMap},
		Models: adapter.ModelSpec{Path: filepath.Join(cfg, "opencode.json"), Format: adapter.ModelJSON, ModelKey: "model"},
	}
}

func (a *Adapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{
		LoginArgs: []string{"auth", "login"},
		Install: &adapter.InstallSpec{
			InstallCmd:    "npm install -g @opencode/cli",
			UpdateCmd:     "opencode upgrade",
			BrewUpdateCmd: "brew upgrade opencode",
			DocsURL:       "https://opencode.ai/docs",
		},
	}
}

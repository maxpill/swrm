// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package claude integrates Claude Code (~/.claude).
package claude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

type Adapter struct {
	// Home is the Claude config home (default ~/.claude); injectable for tests.
	Home string
	// otherHome is the default or CLAUDE_CONFIG_DIR home that is not Home.
	otherHome string
}

func New() *Adapter {
	h, _ := config.UserHome()
	home, other := adapter.EnvHome(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(h, ".claude"), variant.ProfileHomes("claude")...)
	return &Adapter{Home: home, otherHome: other}
}

func (a *Adapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "claude", DisplayName: "Claude Code", Binary: "claude"}
}

func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{
		LocalSessionEnumeration: true,
		IncrementalScan:         true,
		IndexableTranscript:     true,
		StructuredTranscript:    true,
		ResumeByID:              true,
		ResumeLatest:            true,
		// Fork is false: prefix-truncating a real transcript, thinking blocks and tool ids
		// included, is not verified to resume. The one verified form is a hand-written
		// text-only transcript (Seed); handoff forks through claude's own --fork-session via ForkCommand.
		Fork: false,
		// Delete is false because internal/trash already is one: a Claude
		// session is exactly one file, so moving it removes the session
		// completely. A Delete that re-did the file move would be a flag
		// claiming a feature that already exists under x.
		Delete: false,
	}
}

// binary resolves the claude executable: $PATH first, then the default
// native-installer location (~/.local/bin/claude), which shells often reach
// via an alias invisible to exec.
func (a *Adapter) binary() (string, bool) {
	if p, err := exec.LookPath("claude"); err == nil {
		return p, true
	}
	home, _ := config.UserHome()
	p := filepath.Join(home, ".local", "bin", "claude")
	if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
		return p, true
	}
	return "claude", false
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
	return ListSessionsFor(ctx, "claude", homes, "claude", opts)
}

// ListSessionsFor scans Claude-style homes for one CLI id.
func ListSessionsFor(ctx context.Context, cliID string, homes []string, accountCLI string, opts adapter.ListOpts) ([]adapter.Session, error) {
	var files []string
	var kept []adapter.Session
	var errs []error
	store, loadErr := variant.Load()
	if loadErr != nil {
		errs = append(errs, loadErr)
		kept = append(kept, adapter.KnownOutside(opts.Known, cliID, homes)...)
	} else {
		for _, p := range store.ForCLI(accountCLI) {
			if p.Home != "" && !slices.Contains(homes, p.Home) {
				homes = append(homes, p.Home)
			}
		}
	}
	for _, h := range homes {
		matched, unreadable, err := collectSessionFiles(h)
		if err != nil {
			errs = append(errs, err)
			kept = append(kept, adapter.KnownUnder(opts.Known, cliID, h)...)
			continue
		}
		for _, u := range unreadable {
			errs = append(errs, u)
			kept = append(kept, adapter.KnownUnder(opts.Known, cliID, u.(*unreadableDir).dir)...)
		}
		files = append(files, matched...)
	}
	// Index profile home → profile name so each session can record which
	// The first home is a.Home, the default or CLAUDE_CONFIG_DIR when set;
	// the rest are the configured profiles.
	sessions, err := adapter.ScanFiles(ctx, files, opts.Known,
		func(f string, st os.FileInfo, fp string) (adapter.Session, bool) {
			meta, scanErr := scanLight(f)
			if scanErr != nil && meta.messages == 0 && !meta.explicit {
				// Unreadable now, not gone: keep what we knew and retry next scan.
				if known, ok := opts.Known[f]; ok {
					known.Fingerprint = ""
					return known, true
				}
			}
			if meta.messages == 0 && !meta.explicit {
				return adapter.Session{}, false
			}
			// Only files whose fingerprint changed reach this closure, so the
			// extra tail read is paid once per touched transcript.
			branch, model, tailErr := scanTail(f, st.Size())
			if scanErr != nil || tailErr != nil {
				fp = ""
			}
			active := meta.last
			if active.IsZero() {
				active = st.ModTime()
			}
			return adapter.Session{
				CLI:          cliID,
				ID:           strings.TrimSuffix(filepath.Base(f), ".jsonl"),
				Cwd:          meta.cwd,
				Title:        meta.title,
				Branch:       branch,
				Model:        model,
				CreatedAt:    meta.created,
				LastActiveAt: active,
				MessageCount: meta.messages,
				SourcePath:   f,
				Fingerprint:  fp,
			}, true
		})
	if err != nil {
		return nil, err
	}
	sessions = append(sessions, kept...)
	if loadErr == nil {
		adapter.StampAccounts(sessions, profileByHome(store, accountCLI))
	}
	return adapter.FinishList(sessions, opts), adapter.Partial(errs)
}

func (a *Adapter) Preview(ctx context.Context, s adapter.Session, maxTurns int) (string, error) {
	msgs, err := a.Messages(ctx, s)
	if err == nil && len(msgs) > 0 {
		return adapter.FormatLastAIOutput(msgs), nil
	}
	return previewFile(s.SourcePath, maxTurns)
}

func (a *Adapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"-r", s.ID}, Dir: s.Cwd}, nil
}

func (a *Adapter) ResumeLatestCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"-c"}, Dir: cwd}, nil
}

func (a *Adapter) LaunchCommand(cwd string, extraArgs []string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: extraArgs, Dir: cwd}, nil
}

func (a *Adapter) InitialPromptArgs(prompt string) ([]string, error) {
	// A leading "-" would parse as a flag; commander ends options at "--".
	if strings.HasPrefix(prompt, "-") {
		return []string{"--", prompt}, nil
	}
	return []string{prompt}, nil
}

// AddDirArgs uses the = form: --add-dir is variadic and would swallow the prompt.
func (a *Adapter) AddDirArgs(dir string) []string { return []string{"--add-dir=" + dir} }

func (a *Adapter) ForHome(home string) adapter.Adapter {
	c := *a
	c.Home = home
	return &c
}

func (a *Adapter) ConfigTargets() adapter.ConfigTargets {
	// Claude Code keeps .claude.json beside the default ~/.claude, but inside a
	// CLAUDE_CONFIG_DIR (which is how account profiles isolate their homes).
	mcpPath := filepath.Join(a.Home, ".claude.json")
	if userHome, err := config.UserHome(); err == nil && filepath.Clean(a.Home) == filepath.Join(userHome, ".claude") {
		mcpPath = filepath.Join(userHome, ".claude.json")
	}
	return adapter.ConfigTargets{
		SkillsDir:     filepath.Join(a.Home, "skills"),
		MemoryDir:     filepath.Join(a.Home, "memory-global"),
		RulesFile:     filepath.Join(a.Home, "CLAUDE.md"),
		RulesStrategy: adapter.ManagedBlock,
		MCP: adapter.MCPConfigSpec{
			Path:          mcpPath,
			Format:        adapter.MCPClaudeCodeJSON,
			EnvVarSupport: true,
			ServersKey:    "mcpServers",
		},
		Hooks: adapter.HooksSpec{
			ConfigPath: filepath.Join(a.Home, "settings.json"),
			ScriptDir:  filepath.Join(a.Home, "hooks"),
			Contract:   adapter.HooksExitCode,
			AskJSON:    true,
			Payload:    adapter.HookPayloadPreToolUse,
			Binding: adapter.HookBinding{
				RootKey: "hooks",
				Event:   "PreToolUse",
				Matcher: "Bash|Monitor",
			},
			PluginEvents: []string{"SessionStart", "SessionEnd", "PreToolUse", "PostToolUse", "UserPromptSubmit", "Stop", "SubagentStop", "PreCompact", "Notification"},
		},
		Permissions: adapter.PermissionsSpec{Path: filepath.Join(a.Home, "settings.json"), Format: adapter.PermissionsClaude},
		Commands:    adapter.CommandsSpec{Dir: filepath.Join(a.Home, "commands"), Format: adapter.CommandsClaudeMD},
		Agents:      adapter.AgentsSpec{Dir: filepath.Join(a.Home, "agents"), Format: adapter.AgentsClaudeMD},
		Models: adapter.ModelSpec{
			Path: filepath.Join(a.Home, "settings.json"), Format: adapter.ModelJSON,
			ModelKey: "model", EffortKey: "effortLevel", PerModelKey: "modelSettings",
		},
	}
}

func (a *Adapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{
		LoginArgs: []string{"auth", "login"},
		Install: &adapter.InstallSpec{
			InstallCmd: "curl -fsSL https://claude.ai/install.sh | bash",
			UpdateCmd:  "claude update",
			DocsURL:    "https://docs.anthropic.com/en/docs/claude-code/setup",
		},
	}
}

// profileByHome maps each profile's home directory to its account name.
// Sessions discovered under a profile home get tagged with that name so
// later resume and handoff can reconstruct the profile environment.
func profileByHome(s *variant.Store, cliID string) map[string]string {
	out := map[string]string{}
	for _, p := range s.ForCLI(cliID) {
		if p.Home != "" {
			out[p.Home] = p.Name
		}
	}
	return out
}

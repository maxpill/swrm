// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package antigravity integrates Google Antigravity CLI (agy). Conversations
// are per-uuid SQLite files under conversations/, each holding the steps of
// one thread. The JSON caches beside them are stale — agy writes
// last_conversations.json and history.jsonl but abandoned
// conversation_metadata.json, so the files on disk are the only reliable
// listing.
package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	// Home is the CLI's product dir (default ~/.gemini/antigravity-cli).
	Home string
}

func New() *Adapter {
	home, _ := config.UserHome()
	return &Adapter{Home: filepath.Join(home, ".gemini", "antigravity-cli")}
}

func (a *Adapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "antigravity", DisplayName: "Antigravity", Binary: "agy"}
}

func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{
		LocalSessionEnumeration: true,
		IncrementalScan:         true,
		IndexableTranscript:     true,
		StructuredTranscript:    true,
		ResumeByID:              true,
		ResumeLatest:            true,
	}
}

func (a *Adapter) binary() (string, bool) {
	if p, err := exec.LookPath("agy"); err == nil {
		return p, true
	}
	return "agy", false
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

type metadataFile struct {
	Conversations map[string]conversationEntry `json:"conversations"`
}

type conversationEntry struct {
	Summary struct {
		ID            string   `json:"ID"`
		Title         string   `json:"Title"`
		Preview       string   `json:"Preview"`
		NumSteps      int      `json:"NumSteps"`
		UpdatedAt     string   `json:"UpdatedAt"`
		WorkspaceURIs []string `json:"WorkspaceURIs"`
	} `json:"summary"`
	IsInternal   bool   `json:"is_internal"`
	LastModified string `json:"last_modified_time"`
}

// ListSessions enumerates conversations/*.db — the only live source. It scans
// the default home as well as any isolated profile homes from swrm.
func (a *Adapter) ListSessions(ctx context.Context, opts adapter.ListOpts) ([]adapter.Session, error) {
	homes := []string{a.Home}
	accounts := map[string]string{}
	sessions := make([]adapter.Session, 0, 32)
	var errs []error
	store, loadErr := variant.Load()
	if loadErr != nil {
		errs = append(errs, loadErr)
		sessions = append(sessions, adapter.KnownOutside(opts.Known, "antigravity", homes)...)
	} else {
		for _, p := range store.ForCLI("antigravity") {
			if p.Home != "" {
				profileCliHome := filepath.Join(p.Home, ".gemini", "antigravity-cli")
				accounts[profileCliHome] = p.Name
				if !slices.Contains(homes, profileCliHome) {
					homes = append(homes, profileCliHome)
				}
			}
		}
	}

	for _, home := range homes {
		convDir := filepath.Join(home, "conversations")
		entries, err := os.ReadDir(convDir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var summaries map[string]summary
		if err == nil {
			summaries, err = readSummaries(ctx, home)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Without the listing, or the index that marks sub-agents, keep
			// what is known: a short list would erase this home's history.
			errs = append(errs, err)
			sessions = append(sessions, adapter.KnownUnder(opts.Known, "antigravity", convDir)...)
			continue
		}
		legacy := a.legacyMetadata(home)
		cwds := a.workspaceIndex(home)
		acct := accounts[home]

		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			id, ok := strings.CutSuffix(e.Name(), ".db")
			if !ok || e.IsDir() {
				continue // skips the -shm/-wal siblings too
			}
			sum, hasSummary := summaries[id]
			if sum.child {
				continue
			}
			path := filepath.Join(convDir, e.Name())
			st, err := e.Info()
			if err != nil {
				continue
			}
			fp := adapter.DBFingerprint(path, st)

			// Unchanged since the last scan: reuse it rather than reopen a
			// database. This is what keeps rescanning instant.
			known, hasKnown := opts.Known[path]
			if hasKnown && known.Fingerprint == fp {
				if hasSummary {
					sum.apply(&known)
				}
				if loadErr == nil {
					known.Account = acct
				}
				sessions = append(sessions, known)
				continue
			}

			sess := adapter.Session{
				CLI:          "antigravity",
				ID:           id,
				Cwd:          cwds[id],
				LastActiveAt: st.ModTime(),
				SourcePath:   path,
				Fingerprint:  fp,
				Account:      acct,
			}
			if c, ok := legacy[id]; ok {
				sess.Title = adapter.ExplicitTitle(c.Summary.Title)
				sess.MessageCount = c.Summary.NumSteps
				if t := parseTime(c.LastModified, c.Summary.UpdatedAt); !t.IsZero() && t.After(st.ModTime()) {
					sess.LastActiveAt = t
				}
				if sess.Cwd == "" && len(c.Summary.WorkspaceURIs) > 0 {
					sess.Cwd = strings.TrimPrefix(c.Summary.WorkspaceURIs[0], "file://")
				}
			}
			info, err := readConversation(ctx, path)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			readable := err == nil
			if readable {
				sess.MessageCount = info.Steps
				sess.Model, sess.Branch = info.Model, info.Branch
				if t := adapter.PickTitle([]string{info.Title}); sess.Title == "" && t != "(empty)" {
					sess.Title = t
				}
			} else {
				// A failed read must not freeze its result under the new
				// fingerprint: keep what was known, or list the file untitled
				// and let the next scan try again.
				if hasKnown {
					if loadErr == nil {
						known.Account = acct
					}
					sessions = append(sessions, known)
					continue
				}
				sess.Fingerprint = ""
			}
			if c, ok := legacy[id]; ok && sess.Title == "" {
				sess.Title = adapter.ExplicitTitle(c.Summary.Preview)
			}
			if hasSummary {
				sum.apply(&sess)
			}
			if err == nil && info.Steps == 0 && sess.Title == "" && sum.title == "" {
				continue // an empty conversation is not history
			}
			if sess.Title == "" {
				if readable {
					continue // no title and nothing typed — an aborted, empty conversation
				}
				sess.Title = "(untitled)"
			}
			sessions = append(sessions, sess)
		}
	}
	return adapter.FinishList(sessions, opts), adapter.Partial(errs)
}

// legacyMetadata reads the old JSON cache. A missing or unparseable file is
// not an error: it is a cache agy no longer writes.
func (a *Adapter) legacyMetadata(home string) map[string]conversationEntry {
	data, err := os.ReadFile(filepath.Join(home, "cache", "conversation_metadata.json"))
	if err != nil {
		return nil
	}
	var meta metadataFile
	if json.Unmarshal(data, &meta) != nil {
		return nil
	}
	for id, c := range meta.Conversations {
		if c.IsInternal {
			delete(meta.Conversations, id)
		}
	}
	return meta.Conversations
}

// workspaceIndex maps conversation id → cwd. agy records this in two places
// and neither is complete: last_conversations.json keeps only the newest
// conversation per directory, and history.jsonl is a capped prompt ring.
func (a *Adapter) workspaceIndex(home string) map[string]string {
	out := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(home, "cache", "last_conversations.json")); err == nil {
		var byCwd map[string]string
		if json.Unmarshal(data, &byCwd) == nil {
			for cwd, id := range byCwd {
				out[id] = cwd
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var h struct {
			ConversationID string `json:"conversationId"`
			Workspace      string `json:"workspace"`
		}
		if json.Unmarshal([]byte(line), &h) != nil {
			continue
		}
		if h.ConversationID != "" && h.Workspace != "" {
			out[h.ConversationID] = h.Workspace
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// collapseSpace flattens a multi-line prompt into a one-line title.
func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func parseTime(candidates ...string) time.Time {
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, c); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, c); err == nil {
			return t
		}
	}
	return time.Time{}
}

// previewStepCap bounds how much of a conversation the preview decodes. The
// pane shows the opening anyway, and a long agy thread runs to thousands of
// protobuf blobs.
const previewStepCap = 60

// Preview renders the conversation itself. Speakers come from stepSpeaker,
// which is inferred from real conversations rather than a schema swrm owns,
// so an unrecognised step is dropped instead of guessed at.
func (a *Adapter) Preview(ctx context.Context, s adapter.Session, maxTurns int) (string, error) {
	msgs, err := a.Messages(ctx, s)
	if err == nil && len(msgs) > 0 {
		return adapter.FormatLastAIOutput(msgs), nil
	}
	header := fmt.Sprintf("%d steps · last active %s\n",
		s.MessageCount, s.LastActiveAt.Format("2006-01-02 15:04"))

	steps, err := readSteps(ctx, s.SourcePath, previewStepCap)
	if err != nil || len(steps) == 0 {
		return header + "\n(no readable transcript — press enter to resume in Antigravity)", nil
	}
	if maxTurns > 0 && len(steps) > maxTurns {
		steps = steps[:maxTurns]
	}

	var b strings.Builder
	b.WriteString(header)
	last := ""
	for _, st := range steps {
		if st.Tool != nil || st.Note != "" {
			continue
		}
		if st.Speaker != last {
			fmt.Fprintf(&b, "\n▸ %s\n", st.Speaker)
			last = st.Speaker
		}
		b.WriteString(adapter.Truncate(st.Text, 2000))
		b.WriteByte('\n')
	}
	if s.MessageCount > previewStepCap {
		b.WriteString("\n(truncated — press enter to resume in Antigravity)")
	}
	return b.String(), nil
}

func (a *Adapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"--conversation", s.ID}, Dir: s.Cwd}, nil
}

func (a *Adapter) ResumeLatestCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"--continue"}, Dir: cwd}, nil
}

func (a *Adapter) LaunchCommand(cwd string, extraArgs []string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: extraArgs, Dir: cwd}, nil
}

// configDir is ~/.gemini/config — shared with legacy Gemini CLI, distinct
// from the product dir a.Home (~/.gemini/antigravity-cli).
func (a *Adapter) configDir() string {
	return filepath.Join(filepath.Dir(a.Home), "config")
}

func (a *Adapter) InitialPromptArgs(prompt string) ([]string, error) {
	return []string{"--prompt-interactive", prompt}, nil
}

func (a *Adapter) ConfigTargets() adapter.ConfigTargets {
	cfg := a.configDir()
	userGemini := filepath.Dir(a.Home)
	return adapter.ConfigTargets{
		SkillsDir: filepath.Join(cfg, "skills"),
		MemoryDir: filepath.Join(cfg, "memory-global"),
		LegacyMemoryDirs: []string{
			filepath.Join(a.Home, "memory-global"),
			filepath.Join(userGemini, "memory-global"),
		},
		// AGENTS.md, not GEMINI.md: GEMINI.md is a hardcoded path shared
		// across three Google products (confirmed upstream bug #16058).
		RulesFile:     filepath.Join(filepath.Dir(a.Home), "AGENTS.md"),
		RulesStrategy: adapter.ManagedBlock,
		MCP: adapter.MCPConfigSpec{
			Path:       filepath.Join(cfg, "mcp_config.json"),
			Format:     adapter.MCPJSONServers,
			ServersKey: "mcpServers",
		},
		Hooks: adapter.HooksSpec{
			ConfigPath: filepath.Join(cfg, "hooks.json"),
			ScriptDir:  filepath.Join(cfg, "hooks"),
			Contract:   adapter.HooksJSON,
			Payload:    adapter.HookPayloadAntigravity,
			Binding: adapter.HookBinding{
				RootKey: "swrm",
				Event:   "PreToolUse",
				Matcher: "run_command",
			},
		},
		Permissions: adapter.PermissionsSpec{Path: filepath.Join(a.Home, "settings.json"), Format: adapter.PermissionsAgy},
		Commands:    adapter.CommandsSpec{Format: adapter.CommandsAsSkills},
		Agents:      adapter.AgentsSpec{Dir: filepath.Join(cfg, "agents"), Format: adapter.AgentsAgyDir},
		// The effort is part of the model's name: "Gemini 4 Hydrogen (High)".
		Models: adapter.ModelSpec{Path: filepath.Join(a.Home, "settings.json"), Format: adapter.ModelJSON, ModelKey: "model"},
	}
}

func (a *Adapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{
		LoginArgs: []string{"login"},
		Install: &adapter.InstallSpec{
			InstallCmd: "curl -fsSL https://antigravity.google/install.sh | bash",
			UpdateCmd:  "agy update",
			DocsURL:    "https://antigravity.google/docs/cli",
		},
	}
}

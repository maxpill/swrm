// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package cursor integrates Cursor CLI (cursor-agent): launch, resume-latest,
// resume-by-chatId, and MCP config sync. Nothing else, on purpose.
//
// Chats live server-side keyed by chatId, so there is no local storage to
// enumerate — which means no session list, no content search, no reader, no
// export, no fork, no trash and no cost attribution. Every one of those returns
// ErrNotSupported rather than an empty result, because an empty list reads like
// an answer and this is an absence.
//
// Session listing needs a machine-readable format from cursor-agent, which has none:
// `cursor-agent ls` is an interactive picker. Wiring it would mean guessing at a vendor's format.
//
// Skills and rules materialization would need conversion to Cursor's .mdc
// format and is likewise not attempted.
package cursor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
)

type Adapter struct{}

func New() *Adapter { return &Adapter{} }

func (a *Adapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "cursor", DisplayName: "Cursor CLI", Binary: "cursor-agent"}
}

func (a *Adapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{
		ResumeByID:   true, // by chatId, when known
		ResumeLatest: true,
	}
}

func (a *Adapter) binary() (string, bool) {
	if p, err := exec.LookPath("cursor-agent"); err == nil {
		return p, true
	}
	home, _ := config.UserHome()
	p := filepath.Join(home, ".local", "bin", "cursor-agent")
	if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
		return p, true
	}
	return "cursor-agent", false
}

func (a *Adapter) Detect(ctx context.Context) (adapter.Detection, error) {
	bin, ok := a.binary()
	home, _ := config.UserHome()
	d := adapter.Detection{Installed: ok, BinaryPath: bin, ConfigHome: filepath.Join(home, ".cursor")}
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
	return nil, adapter.ErrNotSupported
}

func (a *Adapter) Preview(ctx context.Context, s adapter.Session, maxTurns int) (string, error) {
	return "", adapter.ErrNotSupported
}

var errNotInstalled = errors.New("cursor-agent not installed — run `swrm install cursor`")

func (a *Adapter) ResumeCommand(s adapter.Session) (process.Spec, error) {
	bin, ok := a.binary()
	if !ok {
		return process.Spec{}, errNotInstalled
	}
	return process.Spec{Cmd: bin, Args: []string{"--resume", s.ID}, Dir: s.Cwd}, nil
}

func (a *Adapter) ResumeLatestCommand(cwd string) (process.Spec, error) {
	bin, ok := a.binary()
	if !ok {
		return process.Spec{}, errNotInstalled
	}
	return process.Spec{Cmd: bin, Args: []string{"resume"}, Dir: cwd}, nil
}

func (a *Adapter) LaunchCommand(cwd string, extraArgs []string) (process.Spec, error) {
	bin, ok := a.binary()
	if !ok {
		return process.Spec{}, errNotInstalled
	}
	return process.Spec{Cmd: bin, Args: extraArgs, Dir: cwd}, nil
}

func (a *Adapter) InitialPromptArgs(prompt string) ([]string, error) {
	return []string{prompt}, nil
}

func (a *Adapter) ConfigTargets() adapter.ConfigTargets {
	home, _ := config.UserHome()
	return adapter.ConfigTargets{
		// Skills/rules materialization for Cursor needs .mdc conversion —
		// deferred; MCP is plain JSON.
		MCP: adapter.MCPConfigSpec{
			Path:       filepath.Join(home, ".cursor", "mcp.json"),
			Format:     adapter.MCPJSONServers,
			ServersKey: "mcpServers",
		},
	}
}

func (a *Adapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{
		LoginArgs: []string{"login"},
		Install: &adapter.InstallSpec{
			InstallCmd: "curl -fsS https://cursor.com/install | bash",
			UpdateCmd:  "cursor-agent update",
			DocsURL:    "https://cursor.com/docs/cli",
		},
	}
}

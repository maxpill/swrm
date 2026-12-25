// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// seedVerified is the newest opencode a seeded session was resumed on live.
const seedVerified = "1.18.32"

func (a *Adapter) SeedVerifiedThrough() string { return seedVerified }

// Seed writes the conversation as an export document and lets `opencode
// import` validate and store it, so nothing reproduces the vendor's storage.
func (a *Adapter) Seed(ctx context.Context, r adapter.SeedRequest) (adapter.Session, error) {
	bin, ok := a.binary()
	if !ok {
		return adapter.Session{}, fmt.Errorf("opencode is not installed, so it cannot import a session")
	}
	m, err := major(ctx, bin, r.Version)
	if err != nil {
		return adapter.Session{}, err
	}
	document := seedDocument(r)
	if m >= 2 {
		document = seedDocumentV2(r)
	}
	doc, err := adapter.MarshalLine(document)
	if err != nil {
		return adapter.Session{}, err
	}
	dataDir := a.seedDataDir(r.Env)
	id, err := a.importDoc(ctx, bin, doc, r.Cwd, r.Env, dataDir, m >= 2)
	var s adapter.Session
	if err == nil {
		s, err = a.listed(ctx, id)
	}
	if err != nil {
		// The import can store the session and fail after that; its id is ours.
		minted, _ := document["info"].(map[string]any)["id"].(string)
		if sessionIDs(dataDir)[minted] {
			_ = a.Unseed(context.WithoutCancel(ctx), adapter.Session{ID: minted, Cwd: r.Cwd}, r.Env)
		}
	}
	return s, err
}

// Unseed deletes a session Seed created.
func (a *Adapter) Unseed(ctx context.Context, s adapter.Session, env []string) error {
	bin, ok := a.binary()
	if !ok {
		return fmt.Errorf("opencode is not installed, so it cannot delete %s", s.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	m, err := major(ctx, bin, "")
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, deleteArgs(m >= 2, s.ID)...)
	cmd.Dir = existingDir(s.Cwd)
	cmd.Env = env
	if out, err := adapter.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("opencode session delete %s: %w: %s", s.ID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// seedDataDir is the data home the launched opencode will use: XDG_DATA_HOME
// in env when it names one, else the adapter's.
func (a *Adapter) seedDataDir(env []string) string {
	if v, ok := adapter.EnvValue(env, "XDG_DATA_HOME"); ok && v != "" {
		return filepath.Join(v, "opencode")
	}
	return a.DataDir
}

func seedDocument(r adapter.SeedRequest) map[string]any {
	version := seedVerified
	if v := adapter.VersionToken(r.Version); v != "" {
		version = v
	}
	now := r.Now
	if now.IsZero() {
		now = time.Now()
	}
	ms := now.UnixMilli()
	sid := newID("ses", true)
	model := map[string]string{"providerID": "swrm", "modelID": "handoff"}

	var messages []map[string]any
	parent := ""
	for i, t := range r.Turns {
		mid := newID("msg", false)
		created := ms + int64(i)
		part := map[string]any{
			"id": newID("prt", false), "sessionID": sid, "messageID": mid,
			"type": "text", "text": t.Text,
		}
		info := map[string]any{"id": mid, "sessionID": sid, "time": map[string]any{"created": created}}
		if t.User {
			info["role"] = "user"
			info["agent"] = "build"
			info["model"] = model
			parent = mid
		} else {
			info["role"] = "assistant"
			info["parentID"] = parent
			info["mode"] = "build"
			info["agent"] = "build"
			info["path"] = map[string]any{"cwd": r.Cwd, "root": r.Cwd}
			info["cost"] = 0
			info["tokens"] = map[string]any{"input": 0, "output": 0, "reasoning": 0,
				"cache": map[string]any{"read": 0, "write": 0}}
			info["modelID"] = model["modelID"]
			info["providerID"] = model["providerID"]
			info["time"] = map[string]any{"created": created, "completed": created}
		}
		messages = append(messages, map[string]any{"info": info, "parts": []any{part}})
	}
	return map[string]any{
		"info": map[string]any{
			"id": sid, "slug": "swrm-handoff", "projectID": "global", "directory": r.Cwd,
			"title": r.Title, "version": version,
			"time": map[string]any{"created": ms, "updated": ms + int64(len(r.Turns))},
		},
		"messages": messages,
	}
}

// ForkCommand continues a session through opencode's own fork, which 2.x
// keeps only for headless `run`.
func (a *Adapter) ForkCommand(s adapter.Session) (process.Spec, error) {
	if s.Account != "" {
		return process.Spec{}, adapter.ErrNotSupported
	}
	bin, _ := a.binary()
	if m, err := major(context.Background(), bin, ""); err != nil || m >= 2 {
		return process.Spec{}, adapter.ErrNotSupported
	}
	return process.Spec{Cmd: bin, Args: []string{"--session", s.ID, "--fork"}, Dir: s.Cwd}, nil
}

// HeadlessCommand runs one prompt read from stdin. On 2.x the session it
// creates is archived, out of every list, and --standalone keeps it in the
// target's own data home rather than the shared background server's.
func (a *Adapter) HeadlessCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	args := []string{"run"}
	if m, err := major(context.Background(), bin, ""); err == nil && m >= 2 {
		args = append(args, "--standalone", "--archived")
	}
	return process.Spec{Cmd: bin, Args: args, Dir: cwd}, nil
}

var (
	_ adapter.Seeder   = (*Adapter)(nil)
	_ adapter.Forker   = (*Adapter)(nil)
	_ adapter.Headless = (*Adapter)(nil)
)

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// seedVerified is the newest Claude Code a seeded transcript was resumed on
// live: `claude -p --resume <id>` answered from its history.
const seedVerified = "2.1.353"

func (a *Adapter) SeedVerifiedThrough() string { return seedVerified }

// homeFor is the config home a launch with env would use.
func (a *Adapter) homeFor(env []string) string {
	if h, ok := adapter.EnvValue(env, "CLAUDE_CONFIG_DIR"); ok && h != "" {
		return h
	}
	return a.Home
}

type seedRecord struct {
	ParentUUID  *string `json:"parentUuid"`
	IsSidechain bool    `json:"isSidechain"`
	Type        string  `json:"type"`
	Message     any     `json:"message"`
	UUID        string  `json:"uuid"`
	Timestamp   string  `json:"timestamp"`
	UserType    string  `json:"userType"`
	Entrypoint  string  `json:"entrypoint"`
	Cwd         string  `json:"cwd"`
	SessionID   string  `json:"sessionId"`
	Version     string  `json:"version"`
	GitBranch   string  `json:"gitBranch"`
}

type seedUser struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type seedAssistant struct {
	ID           string     `json:"id"`
	Type         string     `json:"type"`
	Role         string     `json:"role"`
	Model        string     `json:"model"`
	Content      []seedText `json:"content"`
	StopReason   string     `json:"stop_reason"`
	StopSequence *string    `json:"stop_sequence"`
	Usage        seedUsage  `json:"usage"`
}

type seedText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type seedUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type seedTitle struct {
	Type        string `json:"type"`
	CustomTitle string `json:"customTitle"`
	SessionID   string `json:"sessionId"`
}

// Seed writes a transcript holding only the records Claude needs to resume:
// a parentUuid chain of plain-text user and assistant messages, then a title.
// Assistant turns carry the "<synthetic>" model Claude itself uses for text it
// did not generate, so nothing claims a model or a thinking signature.
func (a *Adapter) Seed(_ context.Context, r adapter.SeedRequest) (adapter.Session, error) {
	var s adapter.Session
	id := uuid.NewString()
	version := adapter.VersionToken(r.Version)
	if version == "" {
		version = seedVerified
	}
	// Claude files a session under its process's cwd, which the OS reports
	// with symlinks resolved (/tmp is /private/tmp on macOS).
	if real, err := filepath.EvalSymlinks(r.Cwd); err == nil {
		r.Cwd = real
	}
	dir := filepath.Join(a.homeFor(r.Env), "projects", pathKey(r.Cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return s, err
	}
	var lines [][]byte
	var parent *string
	for i, t := range r.Turns {
		rec := seedRecord{
			ParentUUID: parent, Type: "user", UUID: uuid.NewString(),
			Timestamp: r.Now.Add(time.Duration(i) * time.Millisecond).UTC().Format("2006-01-02T15:04:05.000Z"),
			UserType:  "external", Entrypoint: "cli", Cwd: r.Cwd, SessionID: id, Version: version, GitBranch: r.Branch,
		}
		if t.User {
			rec.Message = seedUser{Role: "user", Content: t.Text}
		} else {
			rec.Type = "assistant"
			rec.Message = seedAssistant{
				ID: "msg_" + randHex(12), Type: "message", Role: "assistant", Model: "<synthetic>",
				Content: []seedText{{Type: "text", Text: t.Text}}, StopReason: "end_turn",
			}
		}
		b, err := adapter.MarshalLine(rec)
		if err != nil {
			return s, err
		}
		lines = append(lines, b)
		parent = &rec.UUID
	}
	b, err := adapter.MarshalLine(seedTitle{Type: "custom-title", CustomTitle: r.Title, SessionID: id})
	if err != nil {
		return s, err
	}
	lines = append(lines, b)

	path := filepath.Join(dir, id+".jsonl")
	if err := adapter.WriteLinesAtomic(path, lines); err != nil {
		return s, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return s, err
	}
	return adapter.Session{
		CLI: "claude", ID: id, Cwd: r.Cwd, Title: adapter.ExplicitTitle(r.Title), Branch: r.Branch,
		CreatedAt: r.Now, LastActiveAt: r.Now, MessageCount: len(r.Turns),
		SourcePath: path, Fingerprint: adapter.FileFingerprint(st),
	}, nil
}

// Unseed removes a transcript Seed wrote, and nothing else.
func (a *Adapter) Unseed(_ context.Context, s adapter.Session, env []string) error {
	projects := filepath.Join(a.homeFor(env), "projects") + string(filepath.Separator)
	if !strings.HasPrefix(s.SourcePath, projects) || filepath.Base(s.SourcePath) != s.ID+".jsonl" {
		return fmt.Errorf("%s is not a seeded claude session", s.SourcePath)
	}
	if err := os.Remove(s.SourcePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(filepath.Dir(s.SourcePath)) // only when the seed was all it held
	return nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ForkCommand continues s in a new session through `claude -r --fork-session`.
// A profile's session, or one that ran on another provider, is refused: its
// thinking signatures would not verify against the default account's model.
func (a *Adapter) ForkCommand(s adapter.Session) (process.Spec, error) {
	if s.Account != "" || !strings.HasPrefix(s.Model, "claude") {
		return process.Spec{}, adapter.ErrNotSupported
	}
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"-r", s.ID, "--fork-session"}, Dir: s.Cwd}, nil
}

// HeadlessCommand reads one prompt on stdin and prints the reply.
func (a *Adapter) HeadlessCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"-p", "--no-session-persistence"}, Dir: cwd}, nil
}

// ShapeOf is the key set of each record kind a transcript holds.
func (a *Adapter) ShapeOf(path string) (adapter.Shape, error) {
	sets := map[string]map[string]bool{}
	add := func(kind string, obj map[string]json.RawMessage) {
		if sets[kind] == nil {
			sets[kind] = map[string]bool{}
		}
		for k := range obj {
			sets[kind][k] = true
		}
	}
	err := adapter.EachLine(context.Background(), path, func(_ int, raw []byte) {
		var rec map[string]json.RawMessage
		if json.Unmarshal(raw, &rec) != nil {
			return
		}
		var kind string
		_ = json.Unmarshal(rec["type"], &kind)
		switch kind {
		case "user", "assistant":
			add(kind, rec)
			var msg map[string]json.RawMessage
			if json.Unmarshal(rec["message"], &msg) == nil {
				add(kind+".message", msg)
			}
		case "custom-title":
			add(kind, rec)
		}
	})
	return adapter.ShapeFromSets(sets), err
}

// ReferenceSession is the newest transcript Claude itself wrote under env's
// home: not exclude, and not one a handoff seeded.
func (a *Adapter) ReferenceSession(env []string, exclude string) (string, bool) {
	files, _ := adapter.GlobIn(filepath.Join(a.homeFor(env), "projects"), "*", "*.jsonl")
	return adapter.NewestFile(files, func(f string) bool { return f != exclude && !seeded(f) })
}

// seeded reports whether a transcript opens with a handoff's first message,
// which is the first record Seed writes.
func seeded(path string) bool {
	first, err := adapter.FirstLine(path)
	if err != nil {
		return false
	}
	var l line
	if json.Unmarshal(first, &l) != nil || l.Type != "user" {
		return false
	}
	_, ok := adapter.HandoffTitle(messageRich(l.Message))
	return ok
}

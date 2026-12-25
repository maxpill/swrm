// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/maxpill/swrm/internal/adapter"
)

// SeedVerifiedThrough is the codex-cli version a seeded rollout was resumed on
// live, with the model recalling it.
func (a *Adapter) SeedVerifiedThrough() string { return "0.179.0" }

// Seed writes a rollout in the shape of Codex's own Claude importer. It is not
// registered in state_5.sqlite: Codex indexes a rollout it finds by id itself,
// and the database is never written by swrm.
func (a *Adapter) Seed(ctx context.Context, r adapter.SeedRequest) (adapter.Session, error) {
	if err := ctx.Err(); err != nil {
		return adapter.Session{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return adapter.Session{}, err
	}
	now := r.Now
	if now.IsZero() {
		now = time.Now()
	}
	dir := filepath.Join(a.homeFor(r.Env), "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return adapter.Session{}, err
	}
	path := filepath.Join(dir, fmt.Sprintf("rollout-%s-%s.jsonl", now.Format("2006-01-02T15-04-05"), id))
	if err := adapter.WriteLinesAtomic(path, a.seedLines(r, id.String(), now)); err != nil {
		return adapter.Session{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return adapter.Session{}, err
	}
	return adapter.Session{
		CLI: "codex", ID: id.String(),
		Cwd: r.Cwd, Title: r.Title, Branch: r.Branch,
		CreatedAt: now, LastActiveAt: now, MessageCount: len(r.Turns),
		SourcePath: path, Fingerprint: adapter.FileFingerprint(st),
	}, nil
}

// Unseed removes the rollout Seed wrote, and nothing else.
func (a *Adapter) Unseed(_ context.Context, s adapter.Session, env []string) error {
	root := filepath.Join(a.homeFor(env), "sessions") + string(filepath.Separator)
	name := filepath.Base(s.SourcePath)
	if !strings.HasPrefix(filepath.Clean(s.SourcePath), root) || !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
		return fmt.Errorf("refusing to remove %q: not a rollout under %s", s.SourcePath, root)
	}
	if err := os.Remove(s.SourcePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// homeFor is the CODEX_HOME the launched CLI will use: the last one in env, else the adapter's.
func (a *Adapter) homeFor(env []string) string {
	if h, ok := adapter.EnvValue(env, "CODEX_HOME"); ok && h != "" {
		return h
	}
	return a.Home
}

func (a *Adapter) seedLines(r adapter.SeedRequest, id string, now time.Time) [][]byte {
	version := adapter.VersionToken(r.Version)
	if version == "" {
		version = a.SeedVerifiedThrough()
	}
	var out [][]byte
	ordinal := 0
	add := func(typ string, payload map[string]any) {
		at := now.Add(time.Duration(ordinal) * time.Millisecond)
		line, _ := adapter.MarshalLine(map[string]any{
			"timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"),
			"ordinal":   ordinal, "type": typ, "payload": payload,
		})
		out = append(out, line)
		ordinal++
	}
	stamp := now.UTC().Format("2006-01-02T15:04:05.000Z")
	meta := map[string]any{
		"session_id": id, "id": id, "timestamp": stamp, "cwd": r.Cwd,
		"originator": "swrm", "cli_version": version, "source": "cli",
		"model_provider": "openai", "history_mode": "paginated",
	}
	if r.Branch != "" {
		meta["git"] = map[string]any{"branch": r.Branch}
	}
	add("session_meta", meta)

	item := 0
	message := func(turn, kind, role, itemPart, text string) {
		item++
		partType := "Text"
		if role == "user" {
			partType = "text"
		}
		ev := map[string]any{
			"type": "item_completed", "thread_id": id, "turn_id": turn,
			"item": map[string]any{"type": kind, "id": fmt.Sprintf("item-%d", item),
				"content": []map[string]any{{"type": partType, "text": text}}},
		}
		if role == "assistant" {
			ev["completed_at_ms"] = now.UnixMilli()
		}
		add("event_msg", ev)
		add("response_item", map[string]any{"type": "message", "role": role,
			"content": []map[string]any{{"type": itemPart, "text": text}}})
	}
	for i, n := 0, 1; i < len(r.Turns); n++ {
		if !r.Turns[i].User {
			i++
			continue
		}
		turn := fmt.Sprintf("swrm-handoff-turn-%d", n)
		add("event_msg", map[string]any{
			"type": "task_started", "turn_id": turn, "started_at": now.Unix(),
			"model_context_window": nil, "collaboration_mode_kind": "default",
		})
		message(turn, "UserMessage", "user", "input_text", r.Turns[i].Text)
		i++
		if i >= len(r.Turns) || r.Turns[i].User {
			continue
		}
		reply := r.Turns[i].Text
		i++
		message(turn, "AgentMessage", "assistant", "output_text", reply)
		add("event_msg", map[string]any{
			"type": "task_complete", "turn_id": turn, "last_agent_message": reply,
			"started_at": now.Unix(), "completed_at": now.Unix(),
		})
	}
	return out
}

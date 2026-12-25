// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
)

// Fork writes a new rollout holding everything up to the anchored turn.
//
// This is prefix truncation, never re-parenting: keeping a prefix leaves every
// record that survives with the same neighbours it had, so nothing needs
// rewriting except the header's identity.
//
// The fork is resumable by explicit id straight away. `codex resume <id>`
// resolves an id by walking the sessions tree rather than only consulting
// state_N.sqlite, so the rollout does not have to be indexed first — but it may
// not appear in codex's own interactive picker until codex notices it. swrm
// always launches by id, so that is acceptable; do not "fix" it by writing to
// codex's database.
func (a *Adapter) Fork(ctx context.Context, s adapter.Session, anchor string) (adapter.Session, error) {
	if _, ok := historyDB(s); ok {
		return adapter.Session{}, errNoRollout
	}
	cut, err := parseLineAnchor(anchor)
	if err != nil {
		return adapter.Session{}, err
	}
	if s.SourcePath == "" {
		return adapter.Session{}, fmt.Errorf("codex session %s has no local rollout", s.ID)
	}

	lines, err := readLines(ctx, s.SourcePath)
	if err != nil {
		return adapter.Session{}, err
	}
	if len(lines) == 0 {
		return adapter.Session{}, fmt.Errorf("rollout %s is empty", s.SourcePath)
	}
	if cut >= len(lines) {
		return adapter.Session{}, fmt.Errorf("anchor %q is past the end of a %d-line rollout", anchor, len(lines))
	}

	// A legacy rollout has no typed first line. scanRollout tolerates those via
	// the filename fallback, so they do appear in the list — and codex itself
	// reports "rollout ... is empty" on them. Refusing is the honest answer;
	// forking one would produce a file nothing can read.
	var head rolloutLine
	if json.Unmarshal(lines[0], &head) != nil || head.Type != "session_meta" {
		return adapter.Session{}, fmt.Errorf(
			"rollout %s predates the session_meta header and cannot be forked", filepath.Base(s.SourcePath))
	}

	newID, err := uuid.NewV7()
	if err != nil {
		return adapter.Session{}, err
	}
	now := time.Now()
	header, err := rewriteHeader(lines[0], newID.String(), now)
	if err != nil {
		return adapter.Session{}, err
	}

	if cutsToolCall(lines[1:], cut) {
		return adapter.Session{}, fmt.Errorf("that turn sits inside a tool call whose output comes later; pick another turn")
	}
	out := make([][]byte, 0, cut+1)
	out = append(out, header)
	out = append(out, lines[1:cut+1]...)

	dir := filepath.Join(forkHome(a.Home, s.SourcePath), "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return adapter.Session{}, err
	}
	name := fmt.Sprintf("rollout-%s-%s.jsonl", now.Format("2006-01-02T15-04-05"), newID.String())
	path := filepath.Join(dir, name)
	if err := adapter.WriteLinesAtomic(path, out); err != nil {
		return adapter.Session{}, err
	}

	st, err := os.Stat(path)
	if err != nil {
		return adapter.Session{}, err
	}
	return adapter.Session{
		CLI: "codex", ID: newID.String(),
		Cwd: s.Cwd, Title: s.Title, Branch: s.Branch, Model: s.Model,
		CreatedAt: now, LastActiveAt: now,
		SourcePath: path, Fingerprint: adapter.FileFingerprint(st),
		Account: s.Account,
	}, nil
}

// forkHome is the Codex home the source rollout lives in, so a fork stays in
// its profile's home rather than landing in the default one where the profile
// cannot resume it. Rollouts sit at <home>/sessions/YYYY/MM/DD/<file>.
func forkHome(def, source string) string {
	sessions := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(source))))
	if filepath.Base(sessions) == "sessions" {
		return filepath.Dir(sessions)
	}
	return def
}

// parseLineAnchor reads the "line:<n>" anchor codex messages carry. A rollout's
// message payload has no id of its own, so position is the only handle.
func parseLineAnchor(anchor string) (int, error) {
	rest, ok := strings.CutPrefix(anchor, "line:")
	if !ok {
		return 0, fmt.Errorf("anchor %q is not a codex line anchor", anchor)
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("anchor %q has no line number", anchor)
	}
	return n, nil
}

func readLines(ctx context.Context, path string) ([][]byte, error) {
	var out [][]byte
	err := adapter.EachLine(ctx, path, func(_ int, line []byte) { out = append(out, line) })
	return out, err
}

// rewriteHeader gives the fork its own identity while leaving cwd and git
// alone: those describe where the conversation ran, and forking does not change
// that.
func rewriteHeader(line []byte, newID string, now time.Time) ([]byte, error) {
	var rec map[string]json.RawMessage
	if err := json.Unmarshal(line, &rec); err != nil {
		return nil, err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(rec["payload"], &payload); err != nil {
		return nil, err
	}
	id, err := json.Marshal(newID)
	if err != nil {
		return nil, err
	}
	stamp, err := json.Marshal(now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	payload["id"] = id
	if _, had := payload["session_id"]; had {
		payload["session_id"] = id
	}
	payload["timestamp"] = stamp

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	rec["payload"] = encoded
	rec["timestamp"] = stamp
	return json.Marshal(rec)
}

// cutsToolCall reports whether keeping the first n records separates a tool
// call from its output. A call left without one is what the API rejects when
// the fork is resumed, so such a cut is refused rather than producing a
// rollout that fails on first use. A call that never got an output in the
// original either (an interrupted one) is not the cut's doing; the original
// resumes with it, so the fork may too. Every call kind (function, custom
// tool, local shell) pairs with its output on call_id.
func cutsToolCall(records [][]byte, n int) bool {
	open := map[string]bool{}
	var atCut map[string]bool
	for i, raw := range records {
		if i == n {
			atCut = maps.Clone(open)
		}
		var l rolloutLine
		if json.Unmarshal(raw, &l) != nil || l.Type != "response_item" {
			continue
		}
		var it struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		}
		if json.Unmarshal(l.Payload, &it) != nil || it.CallID == "" {
			continue
		}
		switch {
		case strings.HasSuffix(it.Type, "_call_output"):
			delete(open, it.CallID)
		case strings.HasSuffix(it.Type, "_call"):
			open[it.CallID] = true
		}
	}
	if atCut == nil {
		return false
	}
	for id := range atCut {
		if !open[id] {
			return true
		}
	}
	return false
}

// Delete asks codex to forget a session, which drops the state database row
// that a bare file move would orphan. internal/trash has already moved the
// rollout by the time this runs.
func (a *Adapter) Delete(ctx context.Context, s adapter.Session) error {
	bin, ok := a.binary()
	if !ok {
		return fmt.Errorf("codex is not installed, so it cannot be asked to forget %s", s.ID)
	}
	env, err := account.ResumeEnv("codex", s.Account, s.SourcePath)
	if err != nil {
		return err
	}
	// --force: without a terminal codex refuses to confirm and deletes nothing.
	cmd := exec.CommandContext(ctx, bin, "delete", "--force", s.ID)
	cmd.Env = env
	out, err := adapter.CombinedOutput(cmd)
	if err != nil {
		return fmt.Errorf("codex delete %s: %w: %s", s.ID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SessionFiles is the single rollout; codex keeps nothing else per session on
// disk (its state database is shared, which is what Delete is for). A thread
// history session owns no file of its own.
func (a *Adapter) SessionFiles(s adapter.Session) []string {
	if _, ok := historyDB(s); s.SourcePath == "" || ok {
		return nil
	}
	return []string{s.SourcePath}
}

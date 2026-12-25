// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// threadHistoryDB is where Codex (0.17x+) projects every thread's items. It
// outlives rollouts Codex has removed or compressed to .jsonl.zst, so such a
// thread is read from here.
const threadHistoryDB = "thread_history_1.sqlite"

const historyProbe = "select thread_id, rollout_ordinal, item_type, item_json, created_at_ms from thread_items limit 0"

// errNoRollout: Codex resumes, forks and deletes a thread through its rollout.
var errNoRollout = fmt.Errorf("codex no longer has this conversation's rollout; hand it off to continue it: %w", adapter.ErrNotSupported)

// historyDB is the thread history a session is read from; false for a rollout.
func historyDB(s adapter.Session) (string, bool) {
	db, ok := strings.CutSuffix(s.SourcePath, "#"+s.ID)
	return db, ok && s.ID != "" && filepath.Base(db) == threadHistoryDB
}

type stateRow struct {
	id, rollout, source, cwd, branch, model string
	created, updated                        int64
}

// threadSessions lists the threads of a home that only its thread history
// still holds: not archived, not a sub-agent, not listed from a rollout
// (have), and with no rollout on disk. A thread is fingerprinted by its items
// revision, so a scan re-reads only what Codex changed.
func threadSessions(ctx context.Context, home string, states stateDBs, known map[string]adapter.Session, have map[string]bool) ([]adapter.Session, error) {
	path := filepath.Join(home, threadHistoryDB)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	state, err := states.get(home)
	if err != nil {
		return nil, err
	}
	threads, err := rolloutlessThreads(ctx, state, have)
	if err != nil || len(threads) == 0 {
		return nil, err
	}
	db, err := openDB(path, historyProbe)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	revs, err := itemRevisions(ctx, db)
	if err != nil {
		return nil, err
	}
	var out []adapter.Session
	for _, t := range threads {
		rev, ok := revs[t.id]
		if !ok {
			continue
		}
		src := path + "#" + t.id
		fp := fmt.Sprintf("th-%s-%d", rev, t.updated)
		if k, ok := known[src]; ok && k.CLI == "codex" && k.Fingerprint == fp {
			out = append(out, k)
			continue
		}
		msgs, prompts, err := readThread(ctx, db, t.id, false)
		if err != nil {
			return nil, err
		}
		title := adapter.PickTitle(prompts)
		if title == "(empty)" {
			continue
		}
		out = append(out, adapter.Session{
			CLI:          "codex",
			ID:           t.id,
			Cwd:          t.cwd,
			Title:        title,
			Model:        t.model,
			Branch:       t.branch,
			CreatedAt:    adapter.SaneTime(time.UnixMilli(t.created)),
			LastActiveAt: adapter.SaneTime(time.UnixMilli(t.updated)),
			MessageCount: len(msgs),
			SourcePath:   src,
			Fingerprint:  fp,
		})
	}
	return out, nil
}

// rolloutlessThreads reads the state database's threads whose rollout is not
// on disk. A rollout that cannot be stat'ed for another reason is unknown, and
// its thread is left to the rollout scan.
func rolloutlessThreads(ctx context.Context, db *sql.DB, have map[string]bool) ([]stateRow, error) {
	if db == nil {
		return nil, nil
	}
	if _, err := db.ExecContext(ctx, "select id, rollout_path, source, cwd, git_branch, model, created_at_ms, updated_at_ms, archived from threads limit 0"); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `select id, coalesce(rollout_path, ''), coalesce(source, ''), coalesce(cwd, ''),
		coalesce(git_branch, ''), coalesce(model, ''), coalesce(created_at_ms, created_at * 1000), coalesce(updated_at_ms, updated_at * 1000)
		from threads where archived = 0`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []stateRow
	for rows.Next() {
		var t stateRow
		if err := rows.Scan(&t.id, &t.rollout, &t.source, &t.cwd, &t.branch, &t.model, &t.created, &t.updated); err != nil {
			return nil, err
		}
		if have[t.id] || isSubagent(json.RawMessage(t.source)) {
			continue
		}
		if t.rollout != "" && !strings.HasSuffix(t.rollout, ".zst") {
			if _, err := os.Stat(t.rollout); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// itemRevisions maps each projected thread to its items revision and next ordinal.
func itemRevisions(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `select thread_id, coalesce(items_revision, ''), next_rollout_ordinal from thread_history_projection_state`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	revs := map[string]string{}
	for rows.Next() {
		var id, rev string
		var next int64
		if err := rows.Scan(&id, &rev, &next); err != nil {
			return nil, err
		}
		revs[id] = fmt.Sprintf("%s-%d", rev, next)
	}
	return revs, rows.Err()
}

// historyMessages reads a thread history session.
func historyMessages(ctx context.Context, path, id string, tools bool) ([]adapter.Message, error) {
	db, err := openDB(path, historyProbe)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	msgs, _, err := readThread(ctx, db, id, tools)
	return msgs, err
}

// readThread reads a thread's items as turns, addressed by rollout ordinal,
// plus the first six prompts that may name it. Without tools only the
// messages are decoded.
func readThread(ctx context.Context, db *sql.DB, id string, tools bool) ([]adapter.Message, []string, error) {
	q := "select rollout_ordinal, item_type, item_json, created_at_ms, turn_id from thread_items where thread_id = ? and item_type in ('userMessage', 'agentMessage', 'plan'"
	if tools {
		q += ", 'commandExecution', 'fileChange', 'mcpToolCall', 'webSearch', 'imageView', 'subAgentActivity', 'imageGeneration'"
	}
	notes := turnNotes(ctx, db, id) // before rows: the connection is single
	rows, err := db.QueryContext(ctx, q+") order by rollout_ordinal", id)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var f adapter.ToolFolder
	var prompts []string
	prevTurn := ""
	// pending is an imported call awaiting its result.
	var pending *adapter.ToolCall
	flush := func() {
		if pending != nil {
			f.Add(*pending)
			pending = nil
		}
	}
	for rows.Next() {
		var ord, at int64
		var typ, raw, turnID string
		if err := rows.Scan(&ord, &typ, &raw, &at, &turnID); err != nil {
			return nil, nil, err
		}
		if turnID != prevTurn {
			flush()
			f.Note(notes[prevTurn])
			prevTurn = turnID
		}
		var it completedItem
		if json.Unmarshal([]byte(raw), &it) != nil {
			continue
		}
		var t turn
		switch typ {
		case "userMessage":
			t = turn{role: "user", text: messageText(it.Content), event: true, noisy: true}
		case "agentMessage", "plan":
			t = turn{role: "assistant", text: strings.TrimSpace(it.Text), event: true}
			switch tc, output, kind := importedTool(t.text); kind {
			case importCall:
				flush()
				pending = &tc
				continue
			case importResult:
				if pending != nil {
					pending.Output = adapter.ClipOutput(output)
				}
				flush()
				continue
			case importNotice:
				continue
			}
		default:
			if tc, ok := it.toolCall(); ok {
				flush()
				f.Add(tc)
			}
			continue
		}
		if len(prompts) < 6 && t.prompt() {
			prompts = append(prompts, t.text)
		}
		text := t.shown()
		if text == "" {
			continue
		}
		flush()
		speaker := "You"
		if t.role == "assistant" {
			speaker = "Codex"
		}
		f.Push(adapter.Message{Speaker: speaker, Text: text, At: adapter.SaneTime(time.UnixMilli(at)), Anchor: fmt.Sprintf("ordinal:%d", ord)})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	flush()
	f.Note(notes[prevTurn])
	return f.Messages(), prompts, nil
}

// turnNotes says why a turn ended without a reply: the error of a failed one,
// or that it was interrupted. A database without the table has none.
func turnNotes(ctx context.Context, db *sql.DB, id string) map[string]string {
	rows, err := db.QueryContext(ctx, "select turn_id, status, coalesce(error_json, '') from thread_turns where thread_id = ? and status in ('failed', 'interrupted')", id)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	notes := map[string]string{}
	for rows.Next() {
		var turn, status, errJSON string
		if rows.Scan(&turn, &status, &errJSON) != nil {
			continue
		}
		if status == "interrupted" {
			notes[turn] = "interrupted"
			continue
		}
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal([]byte(errJSON), &e)
		text := adapter.Truncate(strings.Join(strings.Fields(adapter.StripControls(e.Message)), " "), 160)
		notes[turn] = "stopped"
		if text != "" {
			notes[turn] += ": " + text
		}
	}
	return notes
}

// knownThreads are the cached thread history sessions of a home, carried when
// its databases cannot be read.
func knownThreads(known map[string]adapter.Session, home string) []adapter.Session {
	prefix := filepath.Join(home, threadHistoryDB) + "#"
	var out []adapter.Session
	for path, s := range known {
		if s.CLI == "codex" && strings.HasPrefix(path, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// shellWords splits a POSIX shell command line into its words; false when a
// quote is left open.
func shellWords(s string) ([]string, bool) {
	var words []string
	var w strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, false
			}
			w.WriteString(s[i+1 : i+1+j])
			i += j + 1
			inWord = true
		case c == '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`\n", s[i+1]) >= 0 {
					i++
				}
				w.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, false
			}
			inWord = true
		case c == '\\' && i+1 < len(s):
			i++
			if s[i] != '\n' {
				w.WriteByte(s[i])
				inWord = true
			}
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				words = append(words, w.String())
				w.Reset()
				inWord = false
			}
		default:
			w.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, w.String())
	}
	return words, true
}

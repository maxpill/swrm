// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	_ "modernc.org/sqlite"
)

// userStepType is the step kind holding a message the user typed. Verified
// against 78 live conversations: it is always index 0 of a conversation.
const userStepType = 14

// assistantStepType is the step kind holding an assistant reply, reasoning and
// the tool calls it announces.
const assistantStepType = 15

// toolSpeaker marks a step holding tool activity rather than a turn.
const toolSpeaker = "tool"

// stepSpeaker maps a step_type to who it came from. agy ships the schema with
// the CLI, not with swrm, so this table is read off real conversations and a
// CLI update can invalidate it: anything unlisted is skipped rather than
// guessed at, which costs a missing line instead of printing noise.
var stepSpeaker = map[int]string{
	userStepType:      "You",
	assistantStepType: "Assistant",
	132:               toolSpeaker, // every tool since agy 1.6; a kind per tool before it:
	5:                 toolSpeaker, // file edits
	7:                 toolSpeaker, // grep_search
	8:                 toolSpeaker, // view_file
	9:                 toolSpeaker, // list_dir
	21:                toolSpeaker, // run_command
	33:                toolSpeaker, // search_web
}

// step is one rendered row of a conversation.
type step struct {
	Speaker string
	Text    string
	// Anchor is "<steps.idx>:<ordinal>". One steps row can hold several texts,
	// so the row index alone would not identify a turn.
	Anchor string
	At     time.Time
	// Note is why a run stopped, from an error step; it has no Text.
	Note string
	// Tool is a decoded tool step's call; its Text is empty.
	Tool *adapter.ToolCall
}

// wrapperTagRe matches the upper-case tags agy wraps a prompt in
// (<PLAN>…</PLAN>, <USER_REQUEST>…</USER_REQUEST>); the inner text is the prompt.
var wrapperTagRe = regexp.MustCompile(`</?[A-Z][A-Z_]*>`)

// conversationInfo is what one conversation's SQLite file can tell us.
type conversationInfo struct {
	Title string
	// Steps counts the turns Messages renders, not raw step rows.
	Steps int
	// Model and Branch are blank when the file predates the table or field.
	Model, Branch string
}

// openConversation opens a conversation database read-only, preferring an
// immutable connection: it takes no lock and ignores the -wal/-shm files
// entirely, so scanning can never disturb a conversation agy has open.
//
// Ignoring the WAL is only right when there is none: steps agy has not
// checkpointed live there, and an immutable view of the main file reads them
// as missing (or as "database disk image is malformed" — 6 of 98 on a live
// machine). A non-empty -wal, or a failed immutable read, gets a plain
// read-only open, which replays the WAL. It is still read-only and still
// leaves the file's mtime alone (verified), so the fingerprint stays valid.
func openConversation(path string) (*sql.DB, error) {
	if st, err := os.Stat(path + "-wal"); err == nil && st.Size() > 0 {
		return openDSN(path, "")
	}
	db, err := openDSN(path, "&immutable=1")
	if err != nil {
		return nil, err
	}
	if pingSteps(db) == nil {
		return db, nil
	}
	_ = db.Close()
	return openDSN(path, "")
}

func openDSN(path, extra string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)&mode=ro"+extra)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// pingSteps is the cheapest query that proves the file is actually readable;
// sql.Open alone connects lazily and reports nothing.
func pingSteps(db *sql.DB) error {
	var n int
	return db.QueryRow("select count(*) from steps").Scan(&n)
}

// readConversation opens a conversation database read-only and returns its
// step count and opening prompt. agy holds these files open with WAL, so the
// connection is immutable + nolock: no lock is taken and nothing is written,
// including the -shm/-wal recovery a normal open would attempt.
func readConversation(ctx context.Context, path string) (conversationInfo, error) {
	db, err := openConversation(path)
	if err != nil {
		return conversationInfo{}, err
	}
	defer func() { _ = db.Close() }()

	var info conversationInfo
	// The opening prompt is the title; the turn count needs every text-bearing
	// step, so only those two kinds are read.
	rows, err := db.QueryContext(ctx,
		"select step_type, step_payload from steps where step_type in (?, ?) order by idx",
		userStepType, assistantStepType)
	if err != nil {
		return info, fmt.Errorf("read steps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var typ int
		var payload []byte
		if err := rows.Scan(&typ, &payload); err != nil {
			return info, err
		}
		texts := stepTexts(typ, payload)
		info.Steps += len(texts)
		if info.Title == "" && typ == userStepType && len(texts) > 0 {
			info.Title = collapseSpace(wrapperTagRe.ReplaceAllString(texts[0], " "))
		}
	}
	if err := rows.Err(); err != nil {
		return info, err
	}
	info.Model, info.Branch = readMeta(ctx, db)
	return info, nil
}

// readMeta reads the model of the last generation and the trajectory's branch.
// Older databases lack the tables or fields; those stay blank.
func readMeta(ctx context.Context, db *sql.DB) (model, branch string) {
	var row []byte
	if db.QueryRowContext(ctx, "select data from gen_metadata order by idx desc limit 1").Scan(&row) == nil {
		model = modelOf(row)
	}
	row = nil
	if db.QueryRowContext(ctx, "select data from trajectory_metadata_blob limit 1").Scan(&row) == nil {
		branch = branchOf(row)
	}
	return model, branch
}

// readSteps returns the conversation in order. maxSteps of 0 means all of
// them; the preview passes a bound because it only shows the tail anyway,
// and a long conversation is thousands of blobs.
//
// Unlike readConversation this reads every payload, so it belongs off the
// listing path — only the indexer and the preview call it.
func readSteps(ctx context.Context, path string, maxSteps int) ([]step, error) {
	db, err := openConversation(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	q := "select idx, step_type, step_payload from steps order by idx"
	if maxSteps > 0 {
		q = fmt.Sprintf("%s limit %d", q, maxSteps)
	}
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read steps: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []step
	for rows.Next() {
		var idx, typ int
		var payload []byte
		if err := rows.Scan(&idx, &typ, &payload); err != nil {
			return out, err
		}
		if typ == errorStepType {
			if t := errorText(payload); t != "" {
				out = append(out, step{Anchor: fmt.Sprintf("%d:0", idx), Note: "stopped: " + t})
			}
			continue
		}
		speaker, known := stepSpeaker[typ]
		if !known {
			continue
		}
		if speaker == toolSpeaker {
			if tc, ok := toolStepCall(payload); ok {
				out = append(out, step{Speaker: speaker, Anchor: fmt.Sprintf("%d:0", idx), Tool: &tc})
			}
			continue
		}
		for i, text := range stepTexts(typ, payload) {
			out = append(out, step{
				Speaker: speaker,
				Text:    text,
				Anchor:  fmt.Sprintf("%d:%d", idx, i),
				At:      stepTime(payload),
			})
		}
	}
	return out, rows.Err()
}

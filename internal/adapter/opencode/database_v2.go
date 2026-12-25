// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// hasV2 reports whether the database holds OpenCode 2.x's session tables.
func hasV2(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx,
		"select count(*) from sqlite_master where type = 'table' and name in ('session_v2', 'session_message')").Scan(&n)
	return n == 2, err
}

func isV2Session(ctx context.Context, db *sql.DB, id string) (bool, error) {
	if ok, err := hasV2(ctx, db); err != nil || !ok {
		return false, err
	}
	var n int
	err := db.QueryRowContext(ctx, "select count(*) from session_v2 where id = ?", id).Scan(&n)
	return n > 0, err
}

// v2Migrated reports whether OpenCode 2 finished its one-time copy of every
// 1.x session (kv migration.v1-v2). A 2.x delete removes only the session_v2
// row, so from then on a 1.x row is history 2.x no longer has.
func v2Migrated(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	if err := db.QueryRowContext(ctx,
		"select count(*) from sqlite_master where type = 'table' and name = 'kv'").Scan(&n); err != nil || n == 0 {
		return false, err
	}
	var phase sql.NullString
	err := db.QueryRowContext(ctx,
		"select case when json_valid(value) then json_extract(value, '$.phase') end from kv where key = 'migration.v1-v2'").Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return phase.String == "completed", err
}

// hasParts reports whether 2.5.1's session_part table exists: with
// experimental.part_rows (on by default) a new assistant message's content
// items are its rows, and its own content stays empty.
func hasParts(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx,
		"select count(*) from sqlite_master where type = 'table' and name = 'session_part'").Scan(&n)
	return n == 1, err
}

const blank = "' '||char(9)||char(10)||char(13)"

// v2UserText is a user row's prompt.
const v2UserText = "case when json_valid(m.data) then coalesce(json_extract(m.data, '$.text'), '') else '' end"

// v2HasText is true for a row Messages renders as a turn: a user row with a
// prompt, or an assistant row with a non-blank text item inline or, when
// parts, in session_part.
func v2HasText(parts bool) string {
	textItem := func(doc string) string {
		return "json_extract(" + doc + ", '$.type') = 'text' and trim(coalesce(json_extract(" + doc + ", '$.text'), ''), " + blank + ") <> ''"
	}
	assistant := "exists (select 1 from json_each(m.data, '$.content') c where " + textItem("c.value") + ")"
	if parts {
		assistant += " or exists (select 1 from session_part p where p.message_id = m.id and json_valid(p.data) and " + textItem("p.data") + ")"
	}
	return "case when not json_valid(m.data) then 0 " +
		"when m.type = 'user' then trim(coalesce(json_extract(m.data, '$.text'), ''), " + blank + ") <> '' " +
		"else " + assistant + " end"
}

// readV2Sessions lists root, non-archived 2.x sessions and returns every 2.x
// id, which also goes into dbIDs.
func readV2Sessions(ctx context.Context, db *sql.DB, dbIDs map[string]struct{}) ([]databaseSession, map[string]bool, error) {
	if ok, err := hasV2(ctx, db); err != nil || !ok {
		return nil, nil, err
	}
	ids := map[string]bool{}
	idRows, err := db.QueryContext(ctx, "select id from session_v2")
	if err != nil {
		return nil, nil, fmt.Errorf("read opencode 2 session ids: %w", err)
	}
	for idRows.Next() {
		var id string
		if err := idRows.Scan(&id); err != nil {
			_ = idRows.Close()
			return nil, nil, err
		}
		ids[id] = true
		dbIDs[id] = struct{}{}
	}
	if err := idRows.Close(); err != nil {
		return nil, nil, err
	}

	parts, err := hasParts(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	newest := "coalesce((select max(m.time_updated) from session_message m where m.session_id = s.id), 0)"
	if parts {
		newest = "max(" + newest + ", coalesce((select max(p.time_updated) from session_part p where p.session_id = s.id), 0))"
	}
	rows, err := db.QueryContext(ctx,
		"select s.id, s.directory, coalesce(s.title, ''), s.time_created, s.time_updated, "+newest+", "+
			"(select count(*) from session_message m where m.session_id = s.id), "+
			"(select count(*) from session_message m where m.session_id = s.id and m.type in ('user', 'assistant') and "+
			v2HasText(parts)+") "+
			"from session_v2 s where (s.parent_id is null or s.parent_id = '') and s.time_archived is null "+
			"order by s.time_updated desc, s.id")
	if err != nil {
		return nil, nil, fmt.Errorf("read opencode 2 sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []databaseSession
	for rows.Next() {
		s := databaseSession{v2: true}
		if err := rows.Scan(&s.id, &s.directory, &s.title, &s.created, &s.updated, &s.newest, &s.messages, &s.turns); err != nil {
			return nil, nil, err
		}
		out = append(out, s)
	}
	return out, ids, rows.Err()
}

// readV2Model is the model that answered most recently, else the session's.
func readV2Model(ctx context.Context, db *sql.DB, sessionID string) (string, error) {
	var model sql.NullString
	err := db.QueryRowContext(ctx,
		"select coalesce((select json_extract(m.data, '$.model.id') from session_message m "+
			"where m.session_id = s.id and m.type = 'assistant' and json_valid(m.data) order by m.seq desc limit 1), "+
			"case when json_valid(s.model) then json_extract(s.model, '$.id') end) "+
			"from session_v2 s where s.id = ?", sessionID).Scan(&model)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read opencode model for %s: %w", sessionID, err)
	}
	return model.String, nil
}

// readV2FirstPrompt names an untitled session from its first real prompt.
func readV2FirstPrompt(ctx context.Context, db *sql.DB, sessionID string) (string, error) {
	rows, err := db.QueryContext(ctx,
		"select "+v2UserText+" from session_message m where m.session_id = ? and m.type = 'user' order by m.seq limit 5", sessionID)
	if err != nil {
		return "", fmt.Errorf("read opencode prompts for %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var prompt string
		if err := rows.Scan(&prompt); err != nil {
			return "", err
		}
		if title := adapter.PickTitle([]string{prompt}); title != "(empty)" {
			return title, nil
		}
	}
	return "", rows.Err()
}

// v2Message is the part of a session_message row's data Messages reads.
type v2Message struct {
	Text  string `json:"text"`
	Model struct {
		ID string `json:"id"`
	} `json:"model"`
	Content []json.RawMessage `json:"content"`
}

// v2Item is one content item: text, reasoning or a tool call.
type v2Item struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Name  string `json:"name"`
	State struct {
		Status  string          `json:"status"`
		Input   json.RawMessage `json:"input"`
		Content []v2Item        `json:"content"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
		Metadata toolMetadata `json:"metadata"`
	} `json:"state"`
}

// toolCall renders a tool item, with what it returned or the error it failed on.
func (it v2Item) toolCall() adapter.ToolCall {
	var in struct {
		PatchText string `json:"patchText"`
	}
	tc := adapter.NewToolCall(it.Name, it.State.Input)
	if json.Unmarshal(it.State.Input, &in) == nil && in.PatchText != "" {
		tc = adapter.PatchToolCall(it.Name, in.PatchText)
	}
	var out []string
	for _, c := range it.State.Content {
		if c.Type == "text" && c.Text != "" {
			out = append(out, c.Text)
		}
	}
	tc.Output = adapter.ClipOutput(strings.Join(out, "\n"))
	it.State.Metadata.apply(&tc)
	if it.State.Status == "error" {
		tc.Failed, tc.Output = true, adapter.ClipOutput(it.State.Error.Message)
	}
	return tc
}

// readV2Parts maps each assistant message to its session_part rows' items,
// in ordinal order.
func readV2Parts(ctx context.Context, db *sql.DB, sessionID string) (map[string][]json.RawMessage, error) {
	if ok, err := hasParts(ctx, db); err != nil || !ok {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		"select message_id, data from session_part where session_id = ? order by message_id, ordinal", sessionID)
	if err != nil {
		return nil, fmt.Errorf("read opencode parts of %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()
	parts := map[string][]json.RawMessage{}
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		parts[id] = append(parts[id], data)
	}
	return parts, rows.Err()
}

// readV2Messages renders the user and assistant rows. An assistant row's items
// are its session_part rows, then its inline content, as OpenCode reads them;
// tool-only rows fold onto the turns around them.
func readV2Messages(ctx context.Context, db *sql.DB, sessionID string) ([]adapter.Message, error) {
	parts, err := readV2Parts(ctx, db, sessionID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		"select id, type, time_created, data from session_message "+
			"where session_id = ? and type in ('user', 'assistant') order by seq", sessionID)
	if err != nil {
		return nil, fmt.Errorf("read opencode session %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()
	var fold adapter.ToolFolder
	for rows.Next() {
		var id, typ string
		var created int64
		var raw []byte
		if err := rows.Scan(&id, &typ, &created, &raw); err != nil {
			return nil, err
		}
		var data v2Message
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		msg := adapter.Message{Speaker: "You", Text: strings.TrimSpace(data.Text), At: adapter.SaneTime(time.UnixMilli(created)), Anchor: id}
		var tools []adapter.ToolCall
		if typ == "assistant" {
			msg.Speaker = "Assistant"
			if data.Model.ID != "" {
				msg.Speaker = adapter.ShortModel(data.Model.ID)
			}
			var texts []string
			for _, raw := range append(parts[id], data.Content...) {
				var it v2Item
				if json.Unmarshal(raw, &it) != nil {
					continue
				}
				switch it.Type {
				case "text":
					texts = append(texts, it.Text)
				case "tool":
					tools = append(tools, it.toolCall())
				}
			}
			msg.Text = strings.TrimSpace(strings.Join(texts, "\n\n"))
		}
		if msg.Text == "" {
			fold.Add(tools...)
			continue
		}
		fold.Push(msg, tools...)
	}
	return fold.Messages(), rows.Err()
}

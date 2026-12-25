// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// isOpenCodeDB reports a file holding many sessions, so one can be deleted
// while the file lives on.
func isOpenCodeDB(path string) bool { return filepath.Base(path) == "opencode.db" }

// parseOpenCodeDatabaseUsage: records for each assistant message in opencode.db
func parseOpenCodeDatabaseUsage(path string) ([]Record, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=query_only(1)&mode=ro")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	// A child session (a sub-agent's, at any depth) bills to its root. A
	// database without the session tables still has its spend, unattributed upward.
	parents, err := openCodeParents(db)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query("select m.id, m.session_id, m.time_created, m.data from message m " +
		"where json_valid(m.data) and json_extract(m.data, '$.role') = 'assistant'")
	if err != nil {
		return nil, err
	}
	out, err := openCodeRows(rows, "", parents)
	if err != nil {
		return nil, err
	}
	// OpenCode 2 writes to session_message (its message ids are the 1.x ones
	// for a session it copied over, so DedupKey counts those once).
	v2, err := db.Query("select m.id, m.session_id, m.time_created, m.data from session_message m " +
		"where m.type = 'assistant' and json_valid(m.data)")
	if err != nil {
		return out, nil // a 1.x database has no session_message
	}
	more, err := openCodeRows(v2, "assistant", parents)
	return append(out, more...), err
}

// openCodeParents maps each child session to its parent, from the 1.x and 2.x
// session tables (2.x keeps the ids of sessions it copied over).
func openCodeParents(db *sql.DB) (map[string]string, error) {
	parents := map[string]string{}
	for _, table := range []string{"session", "session_v2"} {
		rows, err := db.Query("select id, parent_id from " + table + " where coalesce(parent_id, '') != ''")
		if err != nil {
			continue // a database without this table
		}
		for rows.Next() {
			var id, parent string
			if rows.Scan(&id, &parent) == nil {
				parents[id] = parent
			}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return parents, nil
}

// rootSession follows parent links to the top; the bound ends a cycle.
func rootSession(parents map[string]string, id string) string {
	for range len(parents) {
		parent, ok := parents[id]
		if !ok {
			break
		}
		id = parent
	}
	return id
}

// openCodeRows reads (id, session, created, data) rows into records, keyed to
// the root session; role stands in for a data blob that does not carry its own.
func openCodeRows(rows *sql.Rows, role string, parents map[string]string) ([]Record, error) {
	defer func() { _ = rows.Close() }()
	var out []Record
	for rows.Next() {
		var msgID, sessionID string
		var created int64
		var raw []byte
		if err := rows.Scan(&msgID, &sessionID, &created, &raw); err != nil {
			continue
		}
		var m openCodeMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m.Role == "" {
			m.Role = role
		}
		if m.Time.Created == 0 {
			m.Time.Created = created
		}
		if r, ok := m.record(msgID); ok {
			r.Session = "opencode/" + rootSession(parents, sessionID)
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// openCodeMessage is an assistant message as both OpenCode storage layouts
// hold it.
type openCodeMessage struct {
	Role    string `json:"role"`
	ModelID string `json:"modelID"`
	Model   struct {
		ModelID string `json:"modelID"`
		ID      string `json:"id"` // 2.x
	} `json:"model"`
	Cost float64 `json:"cost"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
	Tokens struct {
		Input     int64 `json:"input"`
		Output    int64 `json:"output"`
		Reasoning int64 `json:"reasoning"`
		Cache     struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
}

// record converts a message, keyed by its id so a message present in both
// the legacy files and opencode.db (the migration keeps both) counts once.
// Reasoning is billed as output; OpenCode reports it separately.
func (m openCodeMessage) record(msgID string) (Record, bool) {
	out := m.Tokens.Output + m.Tokens.Reasoning
	if m.Role != "assistant" || (m.Tokens.Input+out == 0 && m.Cost == 0) {
		return Record{}, false
	}
	model := cmp.Or(m.ModelID, m.Model.ModelID, m.Model.ID)
	return Record{
		Client: "opencode", Model: model, Time: time.UnixMilli(m.Time.Created),
		Input: m.Tokens.Input, Output: out,
		CacheRead: m.Tokens.Cache.Read, CacheWrite: m.Tokens.Cache.Write,
		Cost: m.Cost, VendorCost: m.Cost > 0,
		DedupKey: "opencode/" + msgID, Messages: 1,
	}, true
}

// parseOpenCodeUsage: one record per legacy assistant message file
// (storage/message/<session>/<message-id>.json).
func parseOpenCodeUsage(path string) ([]Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m openCodeMessage
	if json.Unmarshal(data, &m) != nil {
		return nil, nil
	}
	if r, ok := m.record(strings.TrimSuffix(filepath.Base(path), ".json")); ok {
		return []Record{r}, nil
	}
	return nil, nil
}

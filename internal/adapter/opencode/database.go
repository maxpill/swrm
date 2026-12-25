// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	_ "modernc.org/sqlite"
)

type databaseSession struct {
	v2        bool
	id        string
	directory string
	title     string
	created   int64
	updated   int64
	messages  int
	turns     int
	// newest is when a message or part was last written, which can be after
	// updated: a reply's text lands once the session row is done.
	newest int64
}

type databaseMessageData struct {
	Role string `json:"role"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
	ModelID string `json:"modelID"`
	Model   struct {
		ModelID string `json:"modelID"`
	} `json:"model"`
}

// defaultTitleRe matches the placeholder OpenCode gives a session before it
// has named it ("New session - 2026-08-12T…"; "Child session - …" for subagents).
var defaultTitleRe = regexp.MustCompile(`(?i)^(new|child) session - \d{4}-\d{2}-\d{2}T`)

// storedTitle is a title OpenCode itself recorded, "" when it only holds a
// placeholder. Stored titles are names, not prompts, so no prompt filtering.
func storedTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if title == "" || strings.EqualFold(title, "new session") || strings.EqualFold(title, "untitled") ||
		title == "(empty)" || defaultTitleRe.MatchString(title) {
		return ""
	}
	return adapter.ExplicitTitle(title)
}

// All sessions of one database share a file, so each gets a distinct
// SourcePath ("<db>#<id>"): the cache keys by SourcePath, and one shared key
// would collapse every database session into a single entry.
func databaseSource(dbPath, id string) string { return dbPath + "#" + id }

// databaseFile is the database a session lives in.
func databaseFile(s adapter.Session) (string, bool) {
	path, ok := strings.CutSuffix(s.SourcePath, "#"+s.ID)
	if !ok || filepath.Base(path) != "opencode.db" {
		return "", false
	}
	return path, true
}

func isDatabaseSession(s adapter.Session) bool {
	_, ok := databaseFile(s)
	return ok
}

func databaseRoot(s adapter.Session) string {
	if path, ok := databaseFile(s); ok {
		return filepath.Dir(path)
	}
	return ""
}

func openDatabase(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)&mode=ro")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// dbFoldVersion names dbFold's shape; a state at another version is ignored.
const dbFoldVersion = 1

// dbFold is what a database read leaves for the next scan: the ids it holds
// but does not list, which hide a legacy session file of the same id. Kept
// only while legacy files exist, since nothing else needs them.
type dbFold struct {
	Hidden []string `json:"hidden,omitempty"`
}

// listDatabase is readDatabaseSessions, skipped while the database and the
// legacy file list are what the last scan read: its known entries are the
// answer then, and the aggregate counts over every message are not run.
func listDatabase(ctx context.Context, path string, opts adapter.ListOpts, seen map[string]struct{}, legacy []string) ([]adapter.Session, error) {
	st, err := os.Stat(path)
	if err != nil {
		return readDatabaseSessions(ctx, path, opts.Known, seen)
	}
	h := fnv.New64a()
	for _, f := range legacy {
		_, _ = io.WriteString(h, f+"\n")
	}
	fp := fmt.Sprintf("%s legacy:%d:%x", adapter.DBFingerprint(path, st), len(legacy), h.Sum64())
	var fold dbFold
	if prev, ok := opts.Sources.Get(path); ok && prev.V == dbFoldVersion && prev.FP == fp && json.Unmarshal(prev.Fold, &fold) == nil {
		var out []adapter.Session
		for _, s := range opts.Known {
			if p, ok := databaseFile(s); ok && p == path && s.CLI == "opencode" {
				out = append(out, s)
			}
		}
		for _, id := range fold.Hidden {
			seen[id] = struct{}{}
		}
		opts.Sources.Put(path, prev)
		return out, nil
	}
	ids := map[string]struct{}{}
	out, err := readDatabaseSessions(ctx, path, opts.Known, ids)
	maps.Copy(seen, ids)
	if err != nil {
		return out, err
	}
	if len(legacy) > 0 {
		for _, s := range out {
			delete(ids, s.ID)
		}
		fold.Hidden = slices.Sorted(maps.Keys(ids))
	}
	if raw, err := json.Marshal(fold); err == nil {
		opts.Sources.Put(path, adapter.SourceState{V: dbFoldVersion, FP: fp, Fold: raw})
	}
	return out, nil
}

// readDatabaseSessions lists root, non-archived sessions. Message counts come
// from one grouped index scan; everything costlier (model, first prompt) runs
// only for a session whose fingerprint differs from its entry in known.
// dbIDs collects every id the database holds, listed or not: a legacy session
// file for an id the database excluded (a child, archived or empty session)
// must not bring it back.
func readDatabaseSessions(ctx context.Context, path string, known map[string]adapter.Session, dbIDs map[string]struct{}) ([]adapter.Session, error) {
	db, err := openDatabase(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("open opencode database: %w", err)
	}
	defer func() { _ = db.Close() }()

	idRows, err := db.QueryContext(ctx, "select id from session")
	if err != nil {
		return nil, fmt.Errorf("read opencode session ids: %w", err)
	}
	for idRows.Next() {
		var id string
		if err := idRows.Scan(&id); err != nil {
			_ = idRows.Close()
			return nil, err
		}
		dbIDs[id] = struct{}{}
	}
	if err := idRows.Close(); err != nil {
		return nil, err
	}
	v2, v2IDs, err := readV2Sessions(ctx, db, dbIDs)
	if err != nil {
		return nil, err
	}
	migrated, err := v2Migrated(ctx, db)
	if err != nil {
		return nil, err
	}
	sessions := v2
	if !migrated {
		v1, err := readV1Sessions(ctx, db)
		if err != nil {
			return nil, err
		}
		// Mid-migration, a session 2.x already copied is current in session_v2.
		sessions = append(slices.DeleteFunc(v1, func(s databaseSession) bool { return v2IDs[s.id] }), v2...)
	}

	out := make([]adapter.Session, 0, len(sessions))
	for _, row := range sessions {
		source := databaseSource(path, row.id)
		fingerprint := fmt.Sprintf("db%d-%d-%d-%d", row.updated, row.messages, row.turns, row.newest)
		if row.v2 {
			fingerprint = "v2-" + fingerprint
		}
		if cached, ok := known[source]; ok && cached.Fingerprint == fingerprint {
			out = append(out, cached)
			continue
		}
		title := storedTitle(row.title)
		firstPrompt, readModel := readDatabaseFirstPrompt, readDatabaseModel
		if row.v2 {
			firstPrompt, readModel = readV2FirstPrompt, readV2Model
		}
		if title == "" {
			if title, err = firstPrompt(ctx, db, row.id); err != nil {
				return nil, err
			}
			if title == "" {
				continue // no title and nothing typed — an aborted, empty session
			}
		}
		model, err := readModel(ctx, db, row.id)
		if err != nil {
			return nil, err
		}
		out = append(out, adapter.Session{
			CLI:          "opencode",
			ID:           row.id,
			Cwd:          row.directory,
			Title:        title,
			Model:        model,
			MessageCount: row.turns,
			CreatedAt:    adapter.SaneTime(time.UnixMilli(row.created)),
			LastActiveAt: adapter.SaneTime(time.UnixMilli(row.updated)),
			SourcePath:   source,
			Fingerprint:  fingerprint,
		})
	}
	return out, nil
}

// readV1Sessions lists the 1.x session table's root, non-archived rows.
func readV1Sessions(ctx context.Context, db *sql.DB) ([]databaseSession, error) {
	counts, err := readDatabaseCounts(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		"select id, directory, title, time_created, time_updated from session "+
			"where (parent_id is null or parent_id = '') and time_archived is null "+
			"order by time_updated desc, id")
	if err != nil {
		return nil, fmt.Errorf("read opencode sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var sessions []databaseSession
	for rows.Next() {
		var s databaseSession
		if err := rows.Scan(&s.id, &s.directory, &s.title, &s.created, &s.updated); err != nil {
			return nil, err
		}
		c := counts[s.id]
		s.messages, s.turns, s.newest = c.total, c.turns, c.newest
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

type messageCounts struct {
	total, turns int
	newest       int64
}

func readDatabaseCounts(ctx context.Context, db *sql.DB) (map[string]messageCounts, error) {
	// turns counts what Messages renders: user/assistant messages with a
	// non-blank text part (tool-only ones fold into their neighbours). total
	// stays the raw row count so the fingerprint notices any new message.
	rows, err := db.QueryContext(ctx,
		"select m.session_id, count(*), coalesce(sum(json_valid(m.data) and "+
			"json_extract(m.data, '$.role') in ('user', 'assistant') and exists ("+
			"select 1 from part p where p.message_id = m.id and json_valid(p.data) and "+
			"json_extract(p.data, '$.type') = 'text' and "+
			"trim(json_extract(p.data, '$.text'), ' '||char(9)||char(10)||char(13)) <> '')), 0), "+
			"max(max(m.time_updated), coalesce((select max(p.time_updated) from part p where p.session_id = m.session_id), 0)) "+
			"from message m group by m.session_id")
	if err != nil {
		return nil, fmt.Errorf("count opencode messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]messageCounts{}
	for rows.Next() {
		var id string
		var c messageCounts
		if err := rows.Scan(&id, &c.total, &c.turns, &c.newest); err != nil {
			return nil, err
		}
		counts[id] = c
	}
	return counts, rows.Err()
}

// jsonField reads one field of message.data, NULL when the blob is not JSON
// (json_extract on malformed JSON is an error that would abort the query).
func jsonField(path string) string {
	return "case when json_valid(data) then json_extract(data, '" + path + "') end"
}

// readDatabaseModel is the model that answered most recently.
func readDatabaseModel(ctx context.Context, db *sql.DB, sessionID string) (string, error) {
	var model sql.NullString
	err := db.QueryRowContext(ctx,
		"select coalesce("+jsonField("$.modelID")+", "+jsonField("$.model.modelID")+") from message "+
			"where session_id = ? and "+jsonField("$.role")+" = 'assistant' "+
			"order by time_created desc, id desc limit 1", sessionID).Scan(&model)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read opencode model for %s: %w", sessionID, err)
	}
	return model.String, nil
}

// readDatabaseFirstPrompt names an untitled session: the summary title OpenCode
// stored on the first user message, else the first real prompt among the first
// few.
func readDatabaseFirstPrompt(ctx context.Context, db *sql.DB, sessionID string) (string, error) {
	rows, err := db.QueryContext(ctx,
		"select id, "+jsonField("$.summary.title")+" from message "+
			"where session_id = ? and "+jsonField("$.role")+" = 'user' "+
			"order by time_created, id limit 5", sessionID)
	if err != nil {
		return "", fmt.Errorf("read opencode prompts for %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	summary := ""
	for rows.Next() {
		var id string
		var title sql.NullString
		if err := rows.Scan(&id, &title); err != nil {
			return "", err
		}
		if len(ids) == 0 {
			summary = storedTitle(title.String)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	if summary != "" {
		return summary, nil
	}
	for _, id := range ids {
		prompt, err := readDatabasePartText(ctx, db, id)
		if err != nil {
			return "", err
		}
		if title := adapter.PickTitle([]string{prompt}); title != "(empty)" {
			return title, nil
		}
	}
	return "", nil
}

func readDatabasePartText(ctx context.Context, db *sql.DB, messageID string) (string, error) {
	text, _, err := readDatabaseParts(ctx, db, messageID)
	return text, err
}

// readDatabaseParts is a message's text and tool calls, in part order.
func readDatabaseParts(ctx context.Context, db *sql.DB, messageID string) (string, []adapter.ToolCall, error) {
	rows, err := db.QueryContext(ctx,
		"select data from part where message_id = ? order by time_created, id", messageID)
	if err != nil {
		return "", nil, fmt.Errorf("read opencode parts for %s: %w", messageID, err)
	}
	defer func() { _ = rows.Close() }()

	var parts []string
	var tools []adapter.ToolCall
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return "", nil, err
		}
		var part partFile
		if json.Unmarshal(raw, &part) != nil {
			continue
		}
		if part.Type == "text" {
			if text := strings.TrimSpace(part.Text); text != "" {
				parts = append(parts, text)
			}
		} else if tc, ok := toolCall(raw, part.Type); ok {
			tools = append(tools, tc)
		}
	}
	return strings.Join(parts, "\n\n"), tools, rows.Err()
}

func (a *Adapter) databaseMessages(ctx context.Context, sourcePath, sessionID string) ([]adapter.Message, error) {
	db, err := openDatabase(sourcePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	if ok, err := isV2Session(ctx, db, sessionID); err != nil || ok {
		if err != nil {
			return nil, err
		}
		return readV2Messages(ctx, db, sessionID)
	}

	rows, err := db.QueryContext(ctx,
		"select id, time_created, data from message where session_id = ? order by time_created, id", sessionID)
	if err != nil {
		return nil, fmt.Errorf("read opencode session %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	type messageRow struct {
		id      string
		created int64
		data    databaseMessageData
	}
	var messageRows []messageRow
	for rows.Next() {
		var id string
		var created int64
		var raw []byte
		if err := rows.Scan(&id, &created, &raw); err != nil {
			return nil, err
		}
		var data databaseMessageData
		if json.Unmarshal(raw, &data) != nil || (data.Role != "user" && data.Role != "assistant") {
			continue
		}
		messageRows = append(messageRows, messageRow{id: id, created: created, data: data})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	var fold adapter.ToolFolder
	for _, row := range messageRows {
		text, tools, err := readDatabaseParts(ctx, db, row.id)
		if err != nil {
			return nil, err
		}
		if text == "" {
			fold.Add(tools...)
			continue
		}
		at := row.data.Time.Created
		if at == 0 {
			at = row.created
		}
		speaker := "You"
		if row.data.Role == "assistant" {
			speaker = "Assistant"
			if row.data.ModelID != "" {
				speaker = adapter.ShortModel(row.data.ModelID)
			} else if row.data.Model.ModelID != "" {
				speaker = adapter.ShortModel(row.data.Model.ModelID)
			}
		}
		fold.Push(adapter.Message{
			Speaker: speaker,
			Text:    text,
			At:      adapter.SaneTime(time.UnixMilli(at)),
			Anchor:  row.id,
		}, tools...)
	}
	return fold.Messages(), nil
}

// readDatabaseIDs lists every session id, children and archived included.
func readDatabaseIDs(ctx context.Context, path string) ([]string, error) {
	db, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	query := "select id from session"
	if ok, err := hasV2(ctx, db); err != nil {
		return nil, err
	} else if ok {
		query += " union select id from session_v2"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

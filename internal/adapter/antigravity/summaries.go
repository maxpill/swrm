// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// summary is what agy's conversation_summaries.db knows about one
// conversation. That database is the live index: the JSON caches beside it are
// abandoned, and a conversation file alone holds neither its generated title
// nor its workspace.
type summary struct {
	title      string
	cwd        string
	created    time.Time
	lastActive time.Time
	child      bool
	parent     string
}

const summaryTimeLayout = "2006-01-02 15:04:05.999999999-07:00"

// readSummaries returns the summaries of one agy home keyed by conversation
// id, nil when the database is absent. An unreadable one is an error: it is
// also the only record of which conversations are sub-agents. It is opened plain read-only rather than immutable because it
// is written constantly and an immutable view would miss the WAL.
func readSummaries(ctx context.Context, home string) (map[string]summary, error) {
	path := filepath.Join(home, "conversation_summaries.db")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	db, err := openDSN(path, "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	// Older agy builds have no raw_summary column; only the creation time
	// comes from it, so its absence must not cost the whole index.
	rawCol := "null"
	var has int
	if err := db.QueryRowContext(ctx,
		"select count(*) from pragma_table_info('conversation_summaries') where name = 'raw_summary'").Scan(&has); err != nil {
		return nil, err
	}
	if has > 0 {
		rawCol = "raw_summary"
	}
	rows, err := db.QueryContext(ctx,
		"select coalesce(conversation_id, ''), coalesce(title, ''), coalesce(preview, ''), "+
			"coalesce(cast(last_modified_time as text), ''), coalesce(cast(last_user_input_time as text), ''), "+
			"coalesce(workspace_uris, ''), coalesce(parent_conversation_id, ''), "+rawCol+" "+
			"from conversation_summaries")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[string]summary{}
	for rows.Next() {
		var id, title, preview, modified, input, uris, parent string
		var raw []byte
		if rows.Scan(&id, &title, &preview, &modified, &input, &uris, &parent, &raw) != nil {
			continue
		}
		s := summary{
			// preview is agy's generated name until a title is stored.
			title:      adapter.ExplicitTitle(firstNonEmpty(title, preview)),
			cwd:        workspacePath(uris),
			created:    rawSummaryCreated(raw),
			lastActive: latest(parseSummaryTime(modified), parseSummaryTime(input)),
			child:      parent != "",
			parent:     parent,
		}
		out[id] = s
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseSummaryTime(s string) time.Time {
	t, err := time.Parse(summaryTimeLayout, s)
	if err != nil || t.Year() <= 1 {
		return time.Time{}
	}
	return t
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// workspacePath is the first workspace of a JSON list of file:// URIs.
func workspacePath(raw string) string {
	var uris []string
	if json.Unmarshal([]byte(raw), &uris) != nil || len(uris) == 0 {
		return ""
	}
	path := strings.TrimPrefix(uris[0], "file://")
	if p, err := url.PathUnescape(path); err == nil {
		path = p
	}
	return path
}

// summaryCreatedField is the Timestamp holding creation time in the summary
// protobuf (field 3 is the last modification, field 10 the last user input);
// read off live rows, since the schema ships with the CLI.
const summaryCreatedField = 7

// rawSummaryCreated reads the creation time out of the summary protobuf, the
// only place agy records it. Zero when the blob does not carry one.
func rawSummaryCreated(raw []byte) time.Time {
	ts := protoField(raw, summaryCreatedField)
	if ts == nil {
		return time.Time{}
	}
	var sec, nanos uint64
	for buf := ts; len(buf) > 0; {
		tag, n := binary.Uvarint(buf)
		if n <= 0 || tag&7 != 0 {
			break
		}
		v, m := binary.Uvarint(buf[n:])
		if m <= 0 {
			break
		}
		buf = buf[n+m:]
		switch tag >> 3 {
		case 1:
			sec = v
		case 2:
			nanos = v
		}
	}
	if sec == 0 {
		return time.Time{}
	}
	return adapter.SaneTime(time.Unix(int64(sec), int64(nanos)))
}

// protoField returns the payload of the first length-delimited top-level field
// numbered num, nil when absent or the buffer is malformed.
func protoField(buf []byte, num uint64) []byte {
	for len(buf) > 0 {
		tag, n := binary.Uvarint(buf)
		if n <= 0 {
			return nil
		}
		buf = buf[n:]
		switch tag & 7 {
		case 0:
			_, n := binary.Uvarint(buf)
			if n <= 0 {
				return nil
			}
			buf = buf[n:]
		case 1:
			if len(buf) < 8 {
				return nil
			}
			buf = buf[8:]
		case 2:
			size, n := binary.Uvarint(buf)
			if n <= 0 || size > uint64(len(buf[n:])) {
				return nil
			}
			if tag>>3 == num {
				return buf[n : n+int(size)]
			}
			buf = buf[n+int(size):]
		case 5:
			if len(buf) < 4 {
				return nil
			}
			buf = buf[4:]
		default:
			return nil
		}
	}
	return nil
}

// apply overlays what the summary knows onto a scanned or cached session.
func (s summary) apply(sess *adapter.Session) {
	if s.title != "" {
		sess.Title = s.title
	}
	if s.cwd != "" {
		sess.Cwd = s.cwd
	}
	if !s.created.IsZero() {
		sess.CreatedAt = s.created
	}
	if !s.lastActive.IsZero() {
		sess.LastActiveAt = s.lastActive
	}
}

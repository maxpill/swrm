// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/maxpill/swrm/internal/adapter"
)

type rolloutMeta struct {
	id       string
	cwd      string
	branch   string
	model    string
	title    string
	created  time.Time
	last     time.Time
	messages int
	// subagent marks a guardian/thread-spawn rollout: an internal review thread,
	// not a conversation the user had.
	subagent bool
	// real is false for a rollout with no typed user input (an imported
	// slash-command echo, a session opened and abandoned).
	real bool
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// rolloutLine is one JSONL record. Current rollouts wrap their body in
// payload; the legacy August-2025 format puts a message's role and content at
// the top level and carries no timestamp.
type rolloutLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Role      string          `json:"role"`
	Content   []contentPart   `json:"content"`
}

type sessionMeta struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	// Source is a string ("cli") for ordinary sessions and an object with a
	// "subagent" key for guardian reviews and spawned threads.
	Source json.RawMessage `json:"source"`
	// Git is recorded only when the session ran inside a repository, so a
	// rollout from /tmp legitimately has none.
	Git *struct {
		Branch     string `json:"branch"`
		CommitHash string `json:"commit_hash"`
	} `json:"git"`
}

// legacyHeader is the untyped first line of a 2025 rollout.
type legacyHeader struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Git       *struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

// turnContext carries the model actually in use. session_meta names only the
// provider ("openai"), which is not a model.
type turnContext struct {
	Model string `json:"model"`
}

type responseItem struct {
	Type    string        `json:"type"`
	Role    string        `json:"role"`
	Content []contentPart `json:"content"`
}

type eventMsg struct {
	Type    string          `json:"type"`
	Message string          `json:"message"`
	Item    json.RawMessage `json:"item"`
}

var cwdTagRe = regexp.MustCompile(`<cwd>([^<]+)</cwd>`)

// importTurnMarker prefixes the turn ids of a Codex Desktop import of another
// CLI's conversation. Every record of such a rollout is stamped with the
// import time; the real times are the turns' started_at epoch seconds, which
// are not monotonic.
var importTurnMarker = []byte("external-import-turn")

// decodeMarkers are the substrings a line must hold to be worth decoding;
// everything else (tool output, reasoning) costs only a timestamp sniff.
var decodeMarkers = [][]byte{
	[]byte("session_meta"), []byte("turn_context"), []byte(`_message"`), []byte(`"message"`),
}

func hasMarker(line []byte) bool {
	for _, mk := range decodeMarkers {
		if bytes.Contains(line, mk) {
			return true
		}
	}
	return false
}

// tsOf reads the leading "timestamp" value without decoding the record.
func tsOf(b []byte) string {
	head := b[:min(len(b), 96)]
	i := bytes.Index(head, []byte(`"timestamp"`))
	if i < 0 {
		return ""
	}
	rest := head[i+len(`"timestamp"`):]
	q1 := bytes.IndexByte(rest, '"')
	if q1 < 0 {
		return ""
	}
	rest = rest[q1+1:]
	q2 := bytes.IndexByte(rest, '"')
	if q2 < 0 {
		return ""
	}
	return string(rest[:q2])
}

// messageText is a message's text parts, trimmed and joined: input_text and
// output_text in a response_item, text and Text in an item_completed item.
func messageText(parts []contentPart) string {
	var out []string
	for _, c := range parts {
		if c.Type == "input_text" || c.Type == "output_text" || c.Type == "text" || c.Type == "Text" {
			if t := strings.TrimSpace(c.Text); t != "" {
				out = append(out, t)
			}
		}
	}
	return strings.Join(out, "\n\n")
}

// itemMessage extracts a user/assistant message from a response_item record or
// a legacy top-level message record.
func itemMessage(l rolloutLine) (role, text string) {
	switch l.Type {
	case "message":
		role, text = l.Role, messageText(l.Content)
	case "response_item":
		var it responseItem
		if json.Unmarshal(l.Payload, &it) != nil || it.Type != "message" {
			return "", ""
		}
		role, text = it.Role, messageText(it.Content)
	default:
		return "", ""
	}
	if role != "user" && role != "assistant" {
		return "", ""
	}
	return role, text
}

func isSubagent(source json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(source, &obj) != nil {
		return false
	}
	_, ok := obj["subagent"]
	return ok
}

// idFromFilename is the trailing UUID of rollout-<timestamp>-<uuid>.jsonl.
func idFromFilename(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(stem) < 36 {
		return ""
	}
	id := stem[len(stem)-36:]
	if uuid.Validate(id) != nil {
		return ""
	}
	return id
}

// rolloutFoldVersion names rolloutFold's shape and what fold does with a line.
// Bump it when either changes: a stored state at another version is ignored and
// its rollout read from the start.
const rolloutFoldVersion = 1

// rolloutFold is scanRollout's state between lines. Saved in the session cache,
// it lets a grown rollout be read from where the last scan stopped.
type rolloutFold struct {
	N        int    `json:"n"` // lines folded; line 0 may be a legacy header
	HaveMeta bool   `json:"meta,omitempty"`
	ID       string `json:"id,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Created  string `json:"created,omitempty"`
	Model    string `json:"model,omitempty"`
	LastTS   string `json:"ts,omitempty"`
	EvUser   int    `json:"evUser,omitempty"`
	EvAgent  int    `json:"evAgent,omitempty"`
	ItemUser int    `json:"itemUser,omitempty"`
	ItemAsst int    `json:"itemAsst,omitempty"`
	// EvUsers and ItemUsers are the first six prompts of each stream.
	EvUsers     []string `json:"evUsers,omitempty"`
	ItemUsers   []string `json:"itemUsers,omitempty"`
	ImportFirst int64    `json:"importFirst,omitempty"`
	ImportLast  int64    `json:"importLast,omitempty"`
	Subagent    bool     `json:"subagent,omitempty"`
}

// fold takes one line, reporting true at a sub-agent's session_meta: it is
// never listed, so nothing after it is read.
func (f *rolloutFold) fold(line []byte) bool {
	n := f.N
	f.N++
	if ts := tsOf(line); ts != "" {
		f.LastTS = ts
	}
	if n == 0 {
		var h legacyHeader
		if json.Unmarshal(line, &h) == nil && h.Type == "" && h.ID != "" {
			f.HaveMeta = true
			f.ID = h.ID
			if h.Git != nil {
				f.Branch = h.Git.Branch
			}
			f.Created = h.Timestamp
			return false
		}
	}
	if bytes.Contains(line, importTurnMarker) && bytes.Contains(line, []byte(`"task_started"`)) {
		var ev struct {
			Payload struct {
				Type      string `json:"type"`
				TurnID    string `json:"turn_id"`
				StartedAt int64  `json:"started_at"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &ev) == nil && ev.Payload.Type == "task_started" &&
			strings.HasPrefix(ev.Payload.TurnID, string(importTurnMarker)) && ev.Payload.StartedAt > 0 {
			if t := ev.Payload.StartedAt; f.ImportFirst == 0 || t < f.ImportFirst {
				f.ImportFirst = t
			}
			if t := ev.Payload.StartedAt; t > f.ImportLast {
				f.ImportLast = t
			}
		}
		return false
	}
	if !hasMarker(line) && !isCompletedMessage(completedType(line)) {
		return false
	}
	var l rolloutLine
	if json.Unmarshal(line, &l) != nil {
		return false
	}
	switch l.Type {
	case "session_meta":
		if f.HaveMeta {
			return false
		}
		f.HaveMeta = true
		var sm sessionMeta
		if json.Unmarshal(l.Payload, &sm) == nil {
			f.ID = sm.ID
			if f.ID == "" {
				f.ID = sm.SessionID
			}
			f.Cwd = sm.Cwd
			if sm.Git != nil {
				f.Branch = sm.Git.Branch
			}
			f.Subagent = isSubagent(sm.Source)
		}
		f.Created = l.Timestamp
		// Never listed, so never cached: reading on re-parses it every scan.
		return f.Subagent
	case "turn_context":
		var tc turnContext
		if json.Unmarshal(l.Payload, &tc) == nil && tc.Model != "" {
			f.Model = tc.Model
		}
	default:
		t, ok := recordTurn(l)
		if !ok {
			return false
		}
		if !t.event && t.role == "user" && f.Cwd == "" {
			if c := cwdTagRe.FindStringSubmatch(t.text); c != nil {
				f.Cwd = strings.TrimSpace(c[1])
			}
		}
		if t.shown() == "" {
			return false
		}
		users, prompts := &f.ItemUser, &f.ItemUsers
		if t.event {
			users, prompts = &f.EvUser, &f.EvUsers
		}
		switch {
		case t.role == "assistant" && t.event:
			f.EvAgent++
		case t.role == "assistant":
			f.ItemAsst++
		default:
			*users++
			if len(*prompts) < 6 && t.prompt() {
				*prompts = append(*prompts, t.text)
			}
		}
	}
	return false
}

// read folds the lines of r from off to size. It returns the offset just past
// the last newline and the unterminated rest, which a writer may still be
// appending to.
func (f *rolloutFold) read(ctx context.Context, r io.ReaderAt, off, size int64) (int64, []byte, error) {
	br := bufio.NewReaderSize(io.NewSectionReader(r, off, max(0, size-off)), 256*1024)
	for {
		if err := ctx.Err(); err != nil {
			return off, nil, err
		}
		line, err := br.ReadBytes('\n')
		if err == io.EOF {
			return off, line, nil
		}
		if err != nil {
			return off, nil, err
		}
		off += int64(len(line))
		if f.fold(bytes.TrimRight(line, "\r\n")) {
			return off, nil, nil
		}
	}
}

// finish is the rollout's metadata from the lines folded so far.
func (f rolloutFold) finish(path string) rolloutMeta {
	m := rolloutMeta{id: f.ID, cwd: f.Cwd, branch: f.Branch, model: f.Model, subagent: f.Subagent}
	if t, err := time.Parse(time.RFC3339, f.Created); err == nil {
		m.created = t
	}
	if m.subagent {
		return m
	}
	if m.id == "" {
		m.id = idFromFilename(path)
	}
	if f.EvUser > 0 {
		m.messages = f.EvUser + f.EvAgent
		m.title = adapter.PickTitle(f.EvUsers)
	} else {
		m.messages = f.ItemUser + f.ItemAsst
		m.title = adapter.PickTitle(f.ItemUsers)
	}
	m.real = m.title != "(empty)"
	if t, err := time.Parse(time.RFC3339, f.LastTS); err == nil {
		m.last = t
	}
	if last := adapter.SaneTime(time.Unix(f.ImportLast, 0).UTC()); f.ImportLast > 0 && !last.IsZero() {
		m.created, m.last = adapter.SaneTime(time.Unix(f.ImportFirst, 0).UTC()), last
	}
	return m
}

// resumeRollout scans a rollout up to the size st gives (its end when st is
// nil), starting from prev where prev still describes the file's start. keep
// asks for the state a later scan resumes from: the lines up to the last
// newline, so a line still being written is read again in full.
func resumeRollout(ctx context.Context, path string, st os.FileInfo, prev adapter.SourceState, keep bool) (rolloutMeta, *adapter.SourceState, error) {
	file, err := os.Open(path)
	if err != nil {
		return rolloutFold{}.finish(path), nil, err
	}
	defer func() { _ = file.Close() }()
	if st == nil {
		if st, err = file.Stat(); err != nil {
			return rolloutFold{}.finish(path), nil, err
		}
	}
	size := st.Size()
	var f rolloutFold
	off := int64(0)
	if prev.Resumes(file, size, rolloutFoldVersion) && json.Unmarshal(prev.Fold, &f) == nil {
		off = prev.Off
	} else {
		f = rolloutFold{}
	}
	off, rest, err := f.read(ctx, file, off, size)
	if err != nil {
		return f.finish(path), nil, err
	}
	var next *adapter.SourceState
	if keep && !f.Subagent {
		if raw, err := json.Marshal(f); err == nil {
			next = &adapter.SourceState{V: rolloutFoldVersion, Fold: raw}
			if next.Mark(file, off) != nil {
				next = nil
			}
		}
	}
	if len(rest) > 0 {
		f.fold(bytes.TrimRight(rest, "\r\n"))
	}
	return f.finish(path), next, nil
}

// threadNames reads each home's session_index.jsonl once, then its state
// database. Codex appends an index row per rename, so the last row for an id
// wins; the database holds the current name, Codex Desktop's included, and
// beats the index.
func threadNames(ctx context.Context, homes []string, states stateDBs) map[string]string {
	names := map[string]string{}
	for _, h := range homes {
		_ = adapter.EachLine(ctx, filepath.Join(h, "session_index.jsonl"), func(_ int, line []byte) {
			var row struct {
				ID         string `json:"id"`
				ThreadName string `json:"thread_name"`
			}
			if json.Unmarshal(line, &row) != nil || row.ID == "" {
				return
			}
			if t := storedName(row.ThreadName); t != "" {
				names[row.ID] = t
			}
		})
		db, _ := states.get(h)
		stateNames(ctx, db, names)
	}
	return names
}

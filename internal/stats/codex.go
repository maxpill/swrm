// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	_ "modernc.org/sqlite"
)

// codexTotalUsage is the JSON shape of Codex's token usage payloads
// (`total_token_usage`, a token_usage_record's `usage`). Cached_input_tokens
// is a subset of input_tokens in the OpenAI schema — the parser subtracts it
// so it is not double-counted against the cache-read price.
type codexTotalUsage struct {
	In     int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	CW     int64 `json:"cache_write_input_tokens"`
	Out    int64 `json:"output_tokens"`
}

// codexRolloutID is the trailing uuid of rollout-<timestamp>-<uuid>.jsonl,
// the same id the rollout's session_meta carries.
func codexRolloutID(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if i := len(stem) - 36; i > 0 && stem[i-1] == '-' {
		return stem[i:]
	}
	return ""
}

// codexLine is what parseCodexUsage reads of a rollout line.
type codexLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Payload   struct {
		Type           string           `json:"type"`
		Role           string           `json:"role"`
		Model          string           `json:"model"`
		ParentThreadID string           `json:"parent_thread_id"`
		SessionID      string           `json:"session_id"`
		ResponseID     string           `json:"response_id"`
		Usage          *codexTotalUsage `json:"usage"`
		Source         struct {
			Subagent struct {
				ThreadSpawn struct {
					ParentThreadID string `json:"parent_thread_id"`
				} `json:"thread_spawn"`
			} `json:"subagent"`
		} `json:"source"`
		Info *struct {
			Total *codexTotalUsage `json:"total_token_usage"`
			Last  *codexTotalUsage `json:"last_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

// codexUnused reports a rollout line parseCodexUsage can skip on its head alone,
// without decoding it: a compaction's copy of the history, which can be most of a
// rollout, a response item other than an assistant message, an event other than token_count.
func codexUnused(line []byte) bool {
	typ, payloadType, role, ok := codexHead(line)
	switch {
	case !ok:
		return false
	case string(typ) == "compacted":
		return true
	case string(typ) == "response_item":
		return payloadType != nil && string(payloadType) != "message" || role != nil && string(role) != "assistant"
	case string(typ) == "event_msg":
		return payloadType != nil && string(payloadType) != "token_count"
	}
	return false
}

// codexHead reads what Codex writes first on a rollout line,
// {"timestamp":"…"[,"ordinal":N],"type":"…","payload":{"type":"…",…: the
// record type, and the payload's type and role when its leading keys hold
// them as plain strings. ok is false for any other shape.
func codexHead(line []byte) (typ, payloadType, role []byte, ok bool) {
	b := line[:min(len(line), 512)]
	if _, b, ok = headString(b, `{"timestamp":"`); !ok {
		return nil, nil, nil, false
	}
	if rest, found := bytes.CutPrefix(b, []byte(`,"ordinal":`)); found {
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		if n == 0 {
			return nil, nil, nil, false
		}
		b = rest[n:]
	}
	if typ, b, ok = headString(b, `,"type":"`); !ok {
		return nil, nil, nil, false
	}
	if b, ok = bytes.CutPrefix(b, []byte(`,"payload":{`)); !ok {
		return nil, nil, nil, false
	}
	for sep := `"`; ; sep = `,"` {
		key, rest, found := headString(b, sep)
		if !found {
			break
		}
		val, rest, found := headString(rest, `:"`)
		if !found {
			break
		}
		switch string(key) {
		case "type":
			payloadType = val
		case "role":
			role = val
		}
		b = rest
	}
	return typ, payloadType, role, true
}

// headString cuts prefix and then a JSON string without escapes, up to its
// closing quote, off the front of b.
func headString(b []byte, prefix string) ([]byte, []byte, bool) {
	b, ok := bytes.CutPrefix(b, []byte(prefix))
	if !ok {
		return nil, nil, false
	}
	end := bytes.IndexAny(b, `"\`)
	if end < 0 || b[end] != '"' {
		return nil, nil, false
	}
	return b[:end:end], b[end+1:], true
}

// parseCodexUsage: one record per token_usage_record line (one per model
// response, compaction included), or, in rollouts older than those, per
// token_count event that moved the session's running total, timestamped and
// priced at that turn. The total can reset mid-rollout, and then the new total
// is the delta. Repeated identical events carry no delta and produce nothing.
func parseCodexUsage(path string) ([]Record, error) {
	model := "gpt-5"
	var session string
	var prev codexTotalUsage
	seenUsage := false
	var out, responses []Record
	asstMsgs := 0
	replied := false
	unreplied := 0 // token_count records before the first reply; a guardian's hold its parent's total
	err := adapter.EachLine(context.Background(), path, func(_ int, line []byte) {
		if codexUnused(line) || !bytes.Contains(line, tokenCountKey) && !bytes.Contains(line, usageRecordKey) &&
			!bytes.Contains(line, turnContextKey) && !bytes.Contains(line, assistantKey) && !bytes.Contains(line, sessionMetaKey) {
			return
		}
		var doc codexLine
		if json.Unmarshal(line, &doc) != nil {
			return
		}
		switch {
		case doc.Type == "session_meta":
			// A spawned sub-agent's spend belongs to the conversation that spawned it.
			parent := doc.Payload.Source.Subagent.ThreadSpawn.ParentThreadID
			if parent == "" {
				parent = doc.Payload.ParentThreadID
			}
			if parent != "" {
				session = "codex/" + parent
			}
		case doc.Type == "response_item" && doc.Payload.Role == "assistant":
			asstMsgs++
			replied = true
		case doc.Type == "turn_context" && doc.Payload.Model != "":
			model = doc.Payload.Model
		case doc.Type == "token_usage_record" && doc.Payload.Usage != nil:
			u := *doc.Payload.Usage
			cached := min(u.Cached, u.In)
			ts, _ := time.Parse(time.RFC3339, doc.Timestamp)
			r := Record{
				Client: "codex", Model: cmp.Or(doc.Payload.Model, model), Time: ts,
				Input: u.In - cached, Output: u.Out, CacheRead: cached, CacheWrite: u.CW,
				Session: session, Messages: asstMsgs,
			}
			// session_id is the root conversation, also for a sub-agent's sub-agent.
			if doc.Payload.SessionID != "" {
				r.Session = "codex/" + doc.Payload.SessionID
			}
			if doc.Payload.ResponseID != "" {
				r.DedupKey = "codex/" + doc.Payload.ResponseID
			}
			responses = append(responses, r)
			asstMsgs = 0
		case len(responses) > 0:
			// From the first token_usage_record on, token_count only repeats it.
		case doc.Payload.Info != nil && doc.Payload.Info.Total != nil:
			cur := *doc.Payload.Info.Total
			if !seenUsage {
				seenUsage = true
				// A forked rollout's first total includes the parent's inherited usage.
				if last := doc.Payload.Info.Last; last != nil && cur.In > last.In && cur.Out >= last.Out {
					prev = codexTotalUsage{In: cur.In - last.In, Cached: max(0, cur.Cached-last.Cached),
						CW: max(0, cur.CW-last.CW), Out: cur.Out - last.Out}
				}
			}
			d := cur
			if cur.In >= prev.In && cur.Out >= prev.Out {
				d = codexTotalUsage{In: cur.In - prev.In, Cached: cur.Cached - prev.Cached,
					CW: cur.CW - prev.CW, Out: cur.Out - prev.Out}
			}
			prev = cur
			if d.In <= 0 && d.Out <= 0 {
				return
			}
			cached := max(0, min(d.Cached, d.In))
			ts, _ := time.Parse(time.RFC3339, doc.Timestamp)
			r := Record{
				Client: "codex", Model: model, Time: ts,
				Input: d.In - cached, Output: max(0, d.Out), CacheRead: cached, CacheWrite: max(0, d.CW),
				Session: session, Messages: asstMsgs,
			}
			if doc.Timestamp != "" {
				r.DedupKey = "codex/" + doc.Timestamp + "/" + strconv.FormatInt(cur.In, 10) + "/" +
					strconv.FormatInt(cur.Cached, 10) + "/" + strconv.FormatInt(cur.CW, 10) + "/" + strconv.FormatInt(cur.Out, 10)
			}
			out = append(out, r)
			if !replied {
				unreplied++
			}
			asstMsgs = 0
		}
	})
	if err != nil {
		return nil, err
	}
	if len(responses) > 0 {
		out = append(out[unreplied:], responses...)
	}
	if asstMsgs > 0 && len(out) > 0 {
		out[len(out)-1].Messages += asstMsgs
	}
	return out, nil
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	_ "modernc.org/sqlite"
)

// claudeUsage is the usage block of an Anthropic API response.
type claudeUsage struct {
	In  int64 `json:"input_tokens"`
	Out int64 `json:"output_tokens"`
	CW  int64 `json:"cache_creation_input_tokens"`
	CR  int64 `json:"cache_read_input_tokens"`
	TTL struct {
		OneHour int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (u claudeUsage) record(model string, ts time.Time, key string) Record {
	return Record{
		Client: "claude", Model: model, Time: ts,
		Input: u.In, Output: u.Out, CacheRead: u.CR, CacheWrite: u.CW,
		CacheWrite1h: min(u.TTL.OneHour, u.CW),
		DedupKey:     key, Messages: 1,
	}
}

// parseClaudeUsage: one record per API response, deduped last-entry-wins by
// requestId (fallback message.id) — streaming writes multiple cumulative
// lines per response.
func parseClaudeUsage(path string) ([]Record, error) {
	type entry struct {
		rec Record
	}
	order := []string{}
	byKey := map[string]entry{}
	err := adapter.EachLine(context.Background(), path, func(_ int, line []byte) {
		// bytes.Contains, not strings.Contains(string(line)) — this runs over
		// ~1GB of transcripts and the conversion would copy every line.
		if !bytes.Contains(line, usageKey) {
			return
		}
		var doc struct {
			Type      string `json:"type"`
			RequestID string `json:"requestId"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				ID    string       `json:"id"`
				Model string       `json:"model"`
				Usage *claudeUsage `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &doc) != nil || doc.Type != "assistant" || doc.Message.Usage == nil {
			return
		}
		if doc.Message.Model == "<synthetic>" {
			return
		}
		key := doc.RequestID
		if key == "" {
			key = doc.Message.ID
		}
		if key == "" {
			return
		}
		ts, _ := time.Parse(time.RFC3339, doc.Timestamp)
		if _, ok := byKey[key]; !ok {
			order = append(order, key)
		}
		byKey[key] = entry{rec: doc.Message.Usage.record(doc.Message.Model, ts, key)}
	})
	if err != nil {
		return nil, err
	}
	out := make([]Record, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k].rec)
	}
	return out, nil
}

// parseClaudeModelCalls: one record per answered call Claude Code made outside
// the transcript (compaction). Each is a sent line naming the model and a
// came line with the usage, linked to it through parentUuid; calls overlap,
// so the newest sent line is only the fallback.
func parseClaudeModelCalls(path string) ([]Record, error) {
	parent := map[string]string{}
	sent := map[string]string{}
	var lastModel string
	var out []Record
	err := adapter.EachLine(context.Background(), path, func(_ int, line []byte) {
		var doc struct {
			UUID       string `json:"uuid"`
			ParentUUID string `json:"parentUuid"`
			Timestamp  string `json:"timestamp"`
			Attachment struct {
				Type string `json:"type"`
				Sent *struct {
					Model string `json:"model"`
				} `json:"sent"`
				Came *struct {
					RequestID string       `json:"requestId"`
					Usage     *claudeUsage `json:"usage"`
				} `json:"came"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &doc) != nil {
			return
		}
		parent[doc.UUID] = doc.ParentUUID
		a := doc.Attachment
		if a.Type != "model_call" {
			return
		}
		if a.Sent != nil {
			sent[doc.UUID] = a.Sent.Model
			lastModel = a.Sent.Model
		}
		if a.Came == nil || a.Came.Usage == nil {
			return
		}
		model := lastModel
		for id, n := doc.ParentUUID, 0; id != "" && n < len(parent); id, n = parent[id], n+1 {
			if m, ok := sent[id]; ok {
				model = m
				break
			}
		}
		ts, _ := time.Parse(time.RFC3339, doc.Timestamp)
		out = append(out, a.Came.Usage.record(model, ts, cmp.Or(a.Came.RequestID, doc.UUID)))
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

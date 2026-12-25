// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func FuzzScanRollout(f *testing.F) {
	for _, seed := range []string{
		`{"timestamp":"2026-08-01T10:00:00Z","type":"session_meta","payload":{"session_id":"s1","cwd":"/w"}}`,
		`{"timestamp":"t","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}`,
		`{"type":"session_meta","payload":null}`,
		`{"type":"response_item","payload":{"type":"message","content":null}}`,
		`{"timestamp":"t","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-1","started_at":1795513964000}}`,
		`{`, `[]`, `null`, ``, "\x00",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, body string) {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Skip()
		}
		meta, _ := scanRollout(context.Background(), path)
		if strings.ContainsAny(meta.title, "\n\r") {
			t.Errorf("title contains a newline: %q", meta.title)
		}
		// One time JSON cannot hold stops the session cache from saving.
		if _, err := json.Marshal(adapter.Session{CreatedAt: meta.created, LastActiveAt: meta.last}); err != nil {
			t.Errorf("times %v / %v do not marshal: %v", meta.created, meta.last, err)
		}
	})
}

func FuzzItemMessage(f *testing.F) {
	for _, seed := range []string{
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"<send_user_message_question_reply>[{\"answer\":\"yes\"}]</send_user_message_question_reply>"}]}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Plan","text":"# Plan"}}}`,
		`{"type":"other"}`, `{}`, `null`, ``,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		var l rolloutLine
		if json.Unmarshal([]byte(raw), &l) != nil {
			return
		}
		itemMessage(l)
		if t, ok := recordTurn(l); ok {
			_ = t.shown()
		}
	})
}

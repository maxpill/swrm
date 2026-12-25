// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// scanLight reads the head of every transcript on the machine — around a
// gigabyte of vendor-written JSONL. A panic here takes down the session
// browser at startup, before anything is on screen.
func FuzzScanLight(f *testing.F) {
	for _, seed := range []string{
		`{"type":"user","cwd":"/w","timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"hi"}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"assistant","message":{"content":"plain string"}}`,
		`{"type":"attachment","uuid":"q","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"hi","origin":{"kind":"human"}}}`,
		`{"type":"user","timestamp":"not-a-date"}`,
		`{"type":"user","message":null}`,
		`{"type":"user","message":{"content":123}}`,
		`{`, `[]`, `null`, ``, "\x00\x01",
		strings.Repeat(`{"type":"user","message":{"content":"x"}}`+"\n", 200),
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, body string) {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Skip()
		}
		meta, _ := scanLight(path)
		// A title is derived from user text and rendered in a list, so it
		// must stay single-line or it breaks the layout.
		if strings.ContainsAny(meta.title, "\n\r") {
			t.Errorf("title contains a newline: %q", meta.title)
		}
		// One time JSON cannot hold stops the session cache from saving.
		if _, err := json.Marshal(adapter.Session{CreatedAt: meta.created, LastActiveAt: meta.last}); err != nil {
			t.Errorf("times %v / %v do not marshal: %v", meta.created, meta.last, err)
		}
	})
}

func FuzzMessageText(f *testing.F) {
	for _, seed := range []string{
		`{"role":"user","content":"hello"}`,
		`{"role":"user","content":[{"type":"text","text":"a"},{"type":"tool_result"}]}`,
		`{"content":[]}`, `{}`, `null`, ``, `[1,2,3]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := strings.Join(strings.Fields(messageRich([]byte(raw))), " ")
		if strings.ContainsAny(got, "\n\r\t") {
			t.Errorf("flattened text still has whitespace control chars: %q", got)
		}
	})
}

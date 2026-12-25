// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bigCodexRollout is a rollout whose compactions and tool outputs dwarf the
// records usage needs, and mention their needles.
func bigCodexRollout(tb testing.TB) string {
	tb.Helper()
	filler := strings.Repeat(`token_count \"assistant\" `, 20_000)
	var b strings.Builder
	for i := range 200 {
		ts := `{"timestamp":"2026-12-14T11:37:16.000Z","ordinal":` + itoa(i) + `,"type":`
		b.WriteString(ts + `"response_item","payload":{"type":"message","status":"completed","id":"m","role":"assistant","content":[]}}` + "\n")
		b.WriteString(ts + `"response_item","payload":{"type":"function_call_output","call_id":"c","output":"` + filler[:len(filler)/10] + `"}}` + "\n")
		b.WriteString(ts + `"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":` + itoa(100*(i+1)) + `,"output_tokens":` + itoa(10*(i+1)) + `}}}}` + "\n")
		if i%20 == 0 {
			b.WriteString(ts + `"compacted","payload":{"message":"","replacement_history":[{"type":"message","content":"` + filler + `"}]}}` + "\n")
		}
	}
	p := filepath.Join(tb.TempDir(), "rollout-2026-12-14T11-37-16-019fc239-d378-7ca1-872e-e25676400000.jsonl")
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		tb.Fatal(err)
	}
	return p
}

func BenchmarkParseCodexUsage(b *testing.B) {
	p := bigCodexRollout(b)
	st, _ := os.Stat(p)
	b.SetBytes(st.Size())
	for b.Loop() {
		if _, err := parseCodexUsage(p); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCodexHead(t *testing.T) {
	const ts = `{"timestamp":"2026-12-14T11:37:16.000Z",`
	for _, c := range []struct {
		line, typ, payloadType, role string
		ok, unused                   bool
	}{
		{ts + `"ordinal":7,"type":"compacted","payload":{"message":"token_count"}}`, "compacted", "", "", true, true},
		{ts + `"type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"\"assistant\""}}`, "response_item", "function_call_output", "", true, true},
		{ts + `"ordinal":1,"type":"response_item","payload":{"type":"message","id":"m","role":"user","content":["\"assistant\""]}}`, "response_item", "message", "user", true, true},
		{ts + `"ordinal":1,"type":"response_item","payload":{"type":"message","status":"completed","id":"m","role":"assistant"}}`, "response_item", "message", "assistant", true, false},
		{ts + `"type":"response_item","payload":{"type":"message","end_turn":true,"role":"user"}}`, "response_item", "message", "", true, false},
		{ts + `"type":"event_msg","payload":{"type":"agent_message","message":"token_count"}}`, "event_msg", "agent_message", "", true, true},
		{ts + `"type":"event_msg","payload":{"type":"token_count","info":null}}`, "event_msg", "token_count", "", true, false},
		{ts + `"ordinal":19,"type":"token_usage_record","payload":{"thread_id":"t"}}`, "token_usage_record", "", "", true, false},
		{ts + `"type":"session_meta","payload":{"id":"x"}}`, "session_meta", "", "", true, false},
		{`{"type":"compacted","timestamp":"t","payload":{}}`, "", "", "", false, false},
		{ts + `"type":"compac\u0074ed","payload":{}}`, "", "", "", false, false},
		{ts + `"ordinal":"7","type":"compacted","payload":{}}`, "", "", "", false, false},
		{ts + `"type":"compacted"`, "", "", "", false, false},
	} {
		typ, payloadType, role, ok := codexHead([]byte(c.line))
		if string(typ) != c.typ || string(payloadType) != c.payloadType || string(role) != c.role || ok != c.ok || codexUnused([]byte(c.line)) != c.unused {
			t.Errorf("%s: %q %q %q %v, unused %v", c.line, typ, payloadType, role, ok, codexUnused([]byte(c.line)))
		}
	}
}

// Every line the head lets the parser skip is one the full decode would have
// ignored too, so the records are the same with or without the skip.
func TestCodexLinesSkippedByTheirHeadAreUnused(t *testing.T) {
	files, _ := filepath.Glob("testdata/codex-*.jsonl")
	more, _ := filepath.Glob("../adapter/codex/testdata/sessions/*/*/*/*.jsonl")
	skipped := 0
	for _, f := range append(append(files, more...), bigCodexRollout(t)) {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(data)) {
			if !codexUnused([]byte(line)) {
				continue
			}
			skipped++
			var doc codexLine
			if json.Unmarshal([]byte(line), &doc) != nil {
				continue
			}
			p := doc.Payload
			if doc.Type == "session_meta" || doc.Type == "turn_context" || doc.Type == "token_usage_record" ||
				doc.Type == "response_item" && p.Role == "assistant" || p.Info != nil && p.Info.Total != nil {
				t.Errorf("%s: skipped a line the parser reads: %.120s", filepath.Base(f), line)
			}
		}
	}
	if skipped == 0 {
		t.Fatal("no line was skipped")
	}
	got, err := parseCodexUsage(bigCodexRollout(t))
	if err != nil || len(got) != 200 || got[199].Input != 100 || got[199].Messages != 1 {
		t.Fatalf("%d records, %v", len(got), err)
	}
}

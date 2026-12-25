// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func codexRollout(t *testing.T, home, name string, lines ...string) string {
	t.Helper()
	p := filepath.Join(home, ".codex", "sessions", "2026", "08", "01", name)
	body := ""
	for _, l := range lines {
		body += l + "\n"
	}
	writeFile(t, p, body)
	return p
}

func codexTokens(ts string, in, cached, out int) string {
	return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count",` +
		`"info":{"total_token_usage":{"input_tokens":` + itoa(in) + `,"cached_input_tokens":` + itoa(cached) +
		`,"output_tokens":` + itoa(out) + `}}}}`
}

// Spend lands on the turn that incurred it, priced at that turn's model,
// and a running total that resets mid-rollout is not lost.
func TestParseCodexUsageEmitsPerTurnDeltas(t *testing.T) {
	home := fakeHome(t)
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl",
		`{"timestamp":"2026-08-01T10:00:00Z","type":"turn_context","payload":{"model":"gpt-5"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`,
		codexTokens("2026-08-01T10:01:00Z", 1000, 400, 100),
		codexTokens("2026-08-01T10:01:01Z", 1000, 400, 100), // repeated event
		`{"timestamp":"2026-08-02T09:00:00Z","type":"turn_context","payload":{"model":"gpt-5-codex"}}`,
		codexTokens("2026-08-02T09:01:00Z", 1500, 600, 150),
		codexTokens("2026-08-02T09:02:00Z", 300, 100, 30), // reset
	)
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d records, want 3: %+v", len(got), got)
	}
	byTime := map[string]Record{}
	var in, out int64
	for _, r := range got {
		byTime[r.Time.UTC().Format(time.RFC3339)] = r
		in += r.Input + r.CacheRead
		out += r.Output
	}
	if r := byTime["2026-08-01T10:01:00Z"]; r.Model != "gpt-5" || r.Input != 600 || r.CacheRead != 400 || r.Messages != 1 {
		t.Errorf("first turn = %+v", r)
	}
	if r := byTime["2026-08-02T09:01:00Z"]; r.Model != "gpt-5-codex" || r.Input != 300 || r.CacheRead != 200 {
		t.Errorf("second turn = %+v", r)
	}
	if in != 1800 || out != 180 {
		t.Errorf("totals in=%d out=%d, want 1800/180 (reset counted from zero)", in, out)
	}
}

func TestParseCodexUsageAttributesSubagentToParent(t *testing.T) {
	home := fakeHome(t)
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl",
		`{"timestamp":"2026-08-01T10:00:00Z","type":"session_meta","payload":{"id":"019fc239-d378-7ca1-872e-e2567640b2fd",`+
			`"source":{"subagent":{"thread_spawn":{"parent_thread_id":"parent-1","depth":1}}}}}`,
		codexTokens("2026-08-01T10:01:00Z", 1000, 0, 100),
	)
	got, _ := ScanUsage(context.Background())
	if len(got) != 1 || got[0].Session != "codex/parent-1" {
		t.Errorf("got %+v, want the parent's session", got)
	}
}

func TestScanUsageCountsForkedCodexPrefixOnce(t *testing.T) {
	home := fakeHome(t)
	shared := []string{
		codexTokens("2026-08-01T10:01:00Z", 1000, 400, 100),
		codexTokens("2026-08-01T10:02:00Z", 2000, 800, 200),
	}
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl", shared...)
	codexRollout(t, home, "rollout-2026-08-01T11-00-00-019fc239-d378-7ca1-872e-e2567640b2fe.jsonl",
		append(append([]string{}, shared...), codexTokens("2026-08-01T11:01:00Z", 2500, 900, 250))...)
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var in, out int64
	for _, r := range got {
		in += r.Input + r.CacheRead
		out += r.Output
	}
	if in != 2500 || out != 250 {
		t.Errorf("totals in=%d out=%d, want 2500/250 (copied prefix counted once)", in, out)
	}
}

func TestCodexGuardianRolloutUsesParentAndInheritedBaseline(t *testing.T) {
	home := fakeHome(t)
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl",
		`{"timestamp":"2026-08-01T10:00:00Z","type":"session_meta","payload":{"id":"x","parent_thread_id":"parent-9",`+
			`"source":{"subagent":{"other":"guardian"}}}}`,
		`{"timestamp":"2026-08-01T10:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{`+
			`"total_token_usage":{"input_tokens":2000,"cached_input_tokens":1500,"output_tokens":300},`+
			`"last_token_usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":10}}}}`,
		`{"timestamp":"2026-08-01T10:02:00Z","type":"event_msg","payload":{"type":"token_count","info":{`+
			`"total_token_usage":{"input_tokens":2200,"cached_input_tokens":1500,"output_tokens":320},`+
			`"last_token_usage":{"input_tokens":200,"cached_input_tokens":0,"output_tokens":20}}}}`,
	)
	got, _ := ScanUsage(context.Background())
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	var in, out int64
	for _, r := range got {
		if r.Session != "codex/parent-9" {
			t.Errorf("session %q", r.Session)
		}
		in += r.Input + r.CacheRead
		out += r.Output
	}
	if in != 300 || out != 30 {
		t.Errorf("in=%d out=%d, want 300/30", in, out)
	}
}

func codexUsageRecord(ts, respID, sessionID, model string, in, cached, out int) string {
	u := `{"input_tokens":` + itoa(in) + `,"cached_input_tokens":` + itoa(cached) +
		`,"cache_write_input_tokens":0,"output_tokens":` + itoa(out) + `,"reasoning_output_tokens":0}`
	return `{"timestamp":"` + ts + `","type":"token_usage_record","payload":{"session_id":"` + sessionID +
		`","response_id":"` + respID + `","model":"` + model + `","usage":` + u + `,"thread_token_usage":` + u + `}}`
}

// Codex logs one token_usage_record per model response, compaction responses
// included, which no token_count event carries.
func TestCodexUsageRecordsCountEveryResponse(t *testing.T) {
	home := fakeHome(t)
	copyFixture(t, "codex-usage-records.jsonl", filepath.Join(home, ".codex", "sessions", "2026", "12", "14",
		"rollout-2026-12-14T12-37-16-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl"))
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d records, want one per response: %+v", len(got), got)
	}
	byKey := map[string]Record{}
	msgs := 0
	for _, r := range got {
		byKey[r.DedupKey] = r
		msgs += r.Messages
	}
	for key, w := range map[string]Record{
		"codex/resp_a":       {Model: "gpt-6.3-astra", Input: 28133, Output: 183},
		"codex/resp_b":       {Model: "gpt-6.3-astra", Input: 10717, CacheRead: 28288, Output: 249},
		"codex/resp_compact": {Model: "gpt-6.3-astra", Input: 85, CacheRead: 244096, Output: 5011},
		"codex/resp_d":       {Model: "gpt-6.2-sol", Input: 500, CacheRead: 500, Output: 50},
	} {
		r := byKey[key]
		if r.Model != w.Model || r.Input != w.Input || r.CacheRead != w.CacheRead || r.Output != w.Output ||
			r.Session != "codex/019fc239-d378-7ca1-872e-e2567640b2fd" {
			t.Errorf("%s = %+v, want %+v", key, r, w)
		}
	}
	if msgs != 2 {
		t.Errorf("messages = %d, want 2", msgs)
	}
}

// A guardian rollout opens with its parent's running total; only its own
// responses are spend, and that spend is the parent's.
func TestCodexGuardianUsageRecordsSkipTheInheritedTotal(t *testing.T) {
	home := fakeHome(t)
	copyFixture(t, "codex-usage-records-guardian.jsonl", filepath.Join(home, ".codex", "sessions", "2026", "12", "15",
		"rollout-2026-12-15T15-50-05-019fc239-d378-7ca1-872e-e2567640b2fe.jsonl"))
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %+v, want the one guardian response", got)
	}
	if r := got[0]; r.Input+r.CacheRead != 94618 || r.Output != 158 || r.Model != "codex-auto-review" ||
		r.Session != "codex/019fc239-0000-7000-8000-00000000aaaa" {
		t.Errorf("guardian record = %+v", r)
	}
}

// A sub-agent spawned by a sub-agent names its spawner, which is never a
// session; the record's session_id is the conversation's root.
func TestCodexNestedSubagentUsageKeysToTheRootSession(t *testing.T) {
	home := fakeHome(t)
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl",
		`{"timestamp":"2026-08-01T10:00:00Z","type":"session_meta","payload":{"id":"019fc239-d378-7ca1-872e-e2567640b2fd",`+
			`"source":{"subagent":{"thread_spawn":{"parent_thread_id":"mid-agent","depth":2}}}}}`,
		codexUsageRecord("2026-08-01T10:01:00Z", "resp_n", "root-1", "gpt-6.3-astra", 1000, 0, 100),
	)
	got, _ := ScanUsage(context.Background())
	if len(got) != 1 || got[0].Session != "codex/root-1" {
		t.Errorf("got %+v, want the root's session", got)
	}
}

// A rollout written before token_usage_record and resumed by a newer Codex
// keeps its older turns' token_count spend, without counting newer ones twice.
func TestCodexResumedRolloutKeepsTurnsBeforeUsageRecords(t *testing.T) {
	home := fakeHome(t)
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl",
		`{"timestamp":"2026-08-01T10:00:00Z","type":"turn_context","payload":{"model":"gpt-5"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`,
		codexTokens("2026-08-01T10:01:00Z", 1000, 400, 100),
		`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`,
		codexUsageRecord("2026-08-01T10:03:00Z", "resp_new", "019fc239-d378-7ca1-872e-e2567640b2fd", "gpt-6.3-astra", 500, 100, 20),
		codexTokens("2026-08-01T10:03:01Z", 1500, 500, 120),
	)
	got, _ := ScanUsage(context.Background())
	var in, out int64
	for _, r := range got {
		in += r.Input + r.CacheRead
		out += r.Output
	}
	if len(got) != 2 || in != 1500 || out != 120 {
		t.Errorf("got %d records, in=%d out=%d, want 2 / 1500 / 120: %+v", len(got), in, out, got)
	}
}

func TestCodexForkCountsCopiedUsageRecordsOnce(t *testing.T) {
	home := fakeHome(t)
	shared := codexUsageRecord("2026-08-01T10:01:00Z", "resp_shared", "019fc239-d378-7ca1-872e-e2567640b2fd", "gpt-6.3-astra", 1000, 400, 100)
	codexRollout(t, home, "rollout-2026-08-01T10-00-00-019fc239-d378-7ca1-872e-e2567640b2fd.jsonl", shared)
	codexRollout(t, home, "rollout-2026-08-01T11-00-00-019fc239-d378-7ca1-872e-e2567640b2fe.jsonl", shared,
		codexUsageRecord("2026-08-01T11:01:00Z", "resp_fork", "019fc239-d378-7ca1-872e-e2567640b2fe", "gpt-6.3-astra", 300, 0, 30))
	got, _ := ScanUsage(context.Background())
	var in, out int64
	for _, r := range got {
		in += r.Input + r.CacheRead
		out += r.Output
	}
	if in != 1300 || out != 130 {
		t.Errorf("in=%d out=%d, want 1300/130 (copied response counted once)", in, out)
	}
}

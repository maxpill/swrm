// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"path/filepath"
	"testing"
)

func TestParseClaudeUsageReadsOneHourCacheWrites(t *testing.T) {
	home := fakeHome(t)
	writeFile(t, filepath.Join(home, ".claude", "projects", "p1", "s.jsonl"),
		`{"type":"assistant","requestId":"r1","timestamp":"2026-08-01T10:00:00Z","message":{"model":"claude-opus-4",`+
			`"usage":{"input_tokens":1,"output_tokens":1,"cache_creation_input_tokens":500,`+
			`"cache_creation":{"ephemeral_5m_input_tokens":200,"ephemeral_1h_input_tokens":300}}}}`+"\n")
	got, _ := ScanUsage(context.Background())
	if len(got) != 1 || got[0].CacheWrite != 500 || got[0].CacheWrite1h != 300 {
		t.Errorf("got %+v", got)
	}
}

func TestWorkflowSubagentKeysToParentSession(t *testing.T) {
	home := fakeHome(t)
	base := filepath.Join(home, ".claude", "projects", "proj1", "main-sess", "subagents")
	writeFile(t, filepath.Join(base, "agent-a.jsonl"), claudeLine("r1", "claude-haiku-4-5", 400, 40)+"\n")
	writeFile(t, filepath.Join(base, "workflows", "wf_1", "agent-b.jsonl"), claudeLine("r2", "claude-haiku-4-5", 400, 40)+"\n")
	got, err := ScanUsage(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d records, err %v", len(got), err)
	}
	for _, r := range got {
		if r.Session != "claude/main-sess" {
			t.Errorf("%s keyed to %q", r.DedupKey, r.Session)
		}
	}
}

// Claude Code logs compaction calls beside the transcript, in
// subagents/model-calls, as a sent line naming the model and a came line,
// chained to it by parentUuid, carrying the usage.
func TestClaudeCompactionModelCallsBillTheSession(t *testing.T) {
	home := fakeHome(t)
	proj := filepath.Join(home, ".claude", "projects", "-tmp-p1")
	const sess = "5e55a0a0-0000-4000-8000-000000000000"
	copyFixture(t, "claude-model-calls.jsonl.record", filepath.Join(proj, sess, "subagents", "model-calls", "calls.jsonl.record"))
	writeFile(t, filepath.Join(proj, sess+".jsonl"), claudeLine("req_sonnet_call", "claude-sonnet-5-5", 10, 40)+"\n")
	got, err := ScanUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Record{}
	for _, r := range got {
		if _, dup := byKey[r.DedupKey]; dup {
			t.Errorf("%s counted twice", r.DedupKey)
		}
		byKey[r.DedupKey] = r
	}
	if len(got) != 2 {
		t.Fatalf("got %d records, want the two answered calls: %+v", len(got), got)
	}
	if r := byKey["req_opus_call"]; r.Model != "claude-opus-5-5" || r.Input != 4600 || r.CacheRead != 363544 ||
		r.CacheWrite != 738 || r.CacheWrite1h != 738 || r.Output != 7784 || r.Session != "claude/"+sess || r.Messages != 1 {
		t.Errorf("compaction call = %+v", r)
	}
	if r := byKey["req_sonnet_call"]; r.Model != "claude-sonnet-5-5" || r.Session != "claude/"+sess {
		t.Errorf("concurrent call = %+v", r)
	}
}

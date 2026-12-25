// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestSubagentEdits(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "s", "subagents", "workflows", "w")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"assistant","isSidechain":true,"timestamp":"2026-12-20T10:00:00Z","message":{"content":[{"type":"tool_use","id":"1","name":"Edit","input":{"file_path":"/w/a.go","old_string":"x","new_string":"y"}}]}}
{"type":"user","isSidechain":true,"message":{"content":[{"type":"tool_result","tool_use_id":"1","is_error":true,"content":"no"}]}}
{"type":"assistant","isSidechain":true,"timestamp":"2026-12-20T10:01:00Z","message":{"content":[{"type":"text","text":"done"}]}}
`
	if err := os.WriteFile(filepath.Join(sub, "agent-1.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := adapter.Session{SourcePath: filepath.Join(dir, "s.jsonl")}
	got, err := (&Adapter{}).SubagentEdits(t.Context(), s)
	if err != nil || len(got) != 1 || got[0].At.IsZero() {
		t.Fatalf("%+v, %v", got, err)
	}
	if c := got[0].Tools[0]; c.Files[0] != "/w/a.go" || c.Added != 1 || !c.Failed {
		t.Errorf("call = %+v", c)
	}
	if got, err := (&Adapter{}).SubagentEdits(t.Context(), adapter.Session{SourcePath: filepath.Join(dir, "none.jsonl")}); err != nil || got != nil {
		t.Errorf("%v, %v", got, err)
	}
}

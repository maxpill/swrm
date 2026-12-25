// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestEncodeJSONLikeKeepsTheDocumentsKeyOrder(t *testing.T) {
	orig := []byte(`{"z":1,"permission":{"bash":{"*":"deny","git *":"allow","*--force*":"deny"}},"a":[{"y":1,"b":2}]}`)
	var doc map[string]any
	if err := decodeJSON(orig, &doc); err != nil {
		t.Fatal(err)
	}
	doc["new"] = true
	doc["a"].([]any)[0].(map[string]any)["c"] = 3
	out, err := encodeJSONLike(orig, doc)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "z": 1,
  "permission": {
    "bash": {
      "*": "deny",
      "git *": "allow",
      "*--force*": "deny"
    }
  },
  "a": [
    {
      "y": 1,
      "b": 2,
      "c": 3
    }
  ],
  "new": true
}
`
	if string(out) != want {
		t.Fatalf("got\n%s\nwant\n%s", out, want)
	}
}

func TestEncodeJSONLikeWithoutAnOriginalMatchesEncodeJSON(t *testing.T) {
	v := map[string]any{"b": "x && y", "a": []any{json.Number("10000000000000000001"), map[string]any{"d": 1, "c": nil}}}
	got, err := encodeJSONLike(nil, v)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := encodeJSON(v)
	if string(got) != string(want) {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestOrderedObjectWritesInItsOwnOrder(t *testing.T) {
	out, err := encodeJSONLike(nil, map[string]any{"bash": orderedObject{{"*", "allow"}, {"rm *", "deny"}, {"a *", "ask"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"*": "allow",
    "rm *": "deny",
    "a *": "ask"`) {
		t.Fatalf("order not kept:\n%s", out)
	}
}

// An MCP write must not re-sort the rest of opencode.json: OpenCode applies
// permission rules last-match-wins, so sorting can turn a deny into an allow.
func TestSyncMCPKeepsOpenCodePermissionOrder(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	t.Setenv("TAVILY_API_KEY", "secret123")
	target := filepath.Join(t.TempDir(), "opencode.json")
	orig := `{"permission":{"bash":{"*":"deny","git *":"allow","*--force*":"deny"}},"mcp":{}}`
	_ = os.WriteFile(target, []byte(orig), 0o644)
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPOpenCodeJSON, ServersKey: "mcp"}}
	if _, changed, _, err := l.SyncMCP("opencode", spec, &Manifest{}, false); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(target)
	got := string(data)
	if i, j, k := strings.Index(got, `"*": "deny"`), strings.Index(got, `"git *"`), strings.Index(got, `"*--force*"`); i < 0 || i >= j || j >= k {
		t.Fatalf("permission order changed:\n%s", got)
	}
	if strings.Index(got, `"permission"`) > strings.Index(got, `"mcp"`) {
		t.Fatalf("top-level order changed:\n%s", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import "testing"

func TestForeignEntryWithOtherTypeOrDisabledStaysForeign(t *testing.T) {
	remote := MCPDef{URL: "https://x/mcp"}
	local := MCPDef{Command: "npx", Args: []string{"-y", "x"}}
	cases := []struct {
		name  string
		entry map[string]any
		def   MCPDef
		want  bool
	}{
		{"http url", map[string]any{"type": "http", "url": "https://x/mcp"}, remote, true},
		{"opencode remote enabled", map[string]any{"type": "remote", "enabled": true, "url": "https://x/mcp"}, remote, true},
		{"sse url", map[string]any{"type": "sse", "url": "https://x/mcp"}, remote, false},
		{"stdio command", map[string]any{"type": "stdio", "command": "npx", "args": []any{"-y", "x"}}, local, true},
		{"http type on command", map[string]any{"type": "http", "command": "npx", "args": []any{"-y", "x"}}, local, false},
		{"disabled", map[string]any{"type": "remote", "enabled": false, "url": "https://x/mcp"}, remote, false},
	}
	for _, c := range cases {
		if got := foreignMatchesStore(c.entry, c.def); got != c.want {
			t.Errorf("%s: foreignMatchesStore = %v, want %v", c.name, got, c.want)
		}
	}
}

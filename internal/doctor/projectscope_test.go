// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestProjectScopeCheckWarnsOnPerProjectServers(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), ".claude.json")
	body := `{"projects":{"/a":{"mcpServers":{"x":{}}},"/b":{"mcpServers":{}}}}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: cfg, Format: adapter.MCPClaudeCodeJSON}}
	c := projectScopeCheck("claude", spec)
	if c == nil || c.Status != Skip || !strings.Contains(c.Detail, "1 servers in Claude project scope aren't shared") {
		t.Fatalf("check = %+v", c)
	}
	if projectScopeCheck("claude", adapter.ConfigTargets{}) != nil {
		t.Error("a CLI without Claude's format got a project-scope check")
	}
}

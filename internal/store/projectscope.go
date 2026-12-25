// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/maxpill/swrm/internal/adapter"
)

// ClaudeProjectScopeServers counts the MCP servers Claude holds per project
// (~/.claude.json projects[dir].mcpServers). They are reported, never adopted:
// sharing one globally would change where it applies.
func ClaudeProjectScopeServers(spec adapter.MCPConfigSpec) int {
	if spec.Format != adapter.MCPClaudeCodeJSON {
		return 0
	}
	data, err := os.ReadFile(spec.Path)
	if err != nil {
		return 0
	}
	var doc struct {
		Projects map[string]struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		} `json:"projects"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return 0
	}
	n := 0
	for _, p := range doc.Projects {
		n += len(p.MCPServers)
	}
	return n
}

// ProjectScopeAdvice is the one sentence sync and doctor both print.
func ProjectScopeAdvice(cli string, n int) string {
	return fmt.Sprintf("%-12s %d servers in Claude project scope aren't shared — `claude mcp add -s user` or `swrm mcp add`", cli, n)
}

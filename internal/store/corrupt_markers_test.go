// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPullRulesRefusesCorruptMarkers(t *testing.T) {
	for name, content := range map[string]string{
		"end without start": "# mine\n\n" + MarkdownMarkers.End + "\n",
		"start without end": "# mine\n\n" + MarkdownMarkers.Start + "\nbody\n",
		"end before start":  MarkdownMarkers.End + "\n# mine\n" + MarkdownMarkers.Start + "\n",
		// Two blocks are corrupt: the file is refused, so their markers never become canonical rules.
		"two blocks": "# mine\n\n" + MarkdownMarkers.Start + "\na\n" + MarkdownMarkers.End + "\n\n" + MarkdownMarkers.Start + "\nb\n" + MarkdownMarkers.End + "\n",
		"two ends":   "# mine\n\n" + MarkdownMarkers.Start + "\na\n" + MarkdownMarkers.End + "\n" + MarkdownMarkers.End + "\n",
	} {
		l := testLayout(t)
		primary := filepath.Join(t.TempDir(), "CLAUDE.md")
		if err := os.WriteFile(primary, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		changed, _, err := l.PullRules(primary, false)
		if err == nil || changed {
			t.Errorf("%s: PullRules = %v, %v; want an error and no change", name, changed, err)
		}
		if got, _ := l.CanonicalRules(); got != "" {
			t.Errorf("%s: corrupt file leaked into the store: %q", name, got)
		}
	}
}

func TestUpsertBlockRefusesDuplicateMarkers(t *testing.T) {
	block := MarkdownMarkers.Start + "\nold\n" + MarkdownMarkers.End + "\n"
	for name, content := range map[string]string{
		"two blocks": "# mine\n\n" + block + "\n" + block,
		"inner end":  MarkdownMarkers.Start + "\nx\n" + MarkdownMarkers.End + "\ny\n" + MarkdownMarkers.End + "\n",
	} {
		if _, _, err := UpsertBlock(content, "new", MarkdownMarkers); err == nil {
			t.Errorf("%s: UpsertBlock wrote into a file with duplicate markers", name)
		}
		if !BrokenBlock(content, MarkdownMarkers) {
			t.Errorf("%s: BrokenBlock = false", name)
		}
	}
	if _, _, err := UpsertBlock("# mine\n\n"+block, "new", MarkdownMarkers); err != nil {
		t.Errorf("one block: %v", err)
	}
}

func TestRemoveTOMLTableRemovesSubTables(t *testing.T) {
	in := "[mcp_servers.a]\ncommand = \"x\"\n\n[mcp_servers.a.env]\nK = \"v\"\n\n[mcp_servers.ab]\ncommand = \"y\"\n\n[other]\nz = 1\n"
	out := removeTOMLTable(in, "mcp_servers", "a")
	if strings.Contains(out, "mcp_servers.a]") || strings.Contains(out, "mcp_servers.a.env") || strings.Contains(out, "K = ") {
		t.Errorf("sub-table survived:\n%s", out)
	}
	if !strings.Contains(out, "[mcp_servers.ab]") || !strings.Contains(out, "[other]") {
		t.Errorf("unrelated tables removed:\n%s", out)
	}
}

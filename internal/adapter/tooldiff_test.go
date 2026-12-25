// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNewToolCallLabelsAndDiffs(t *testing.T) {
	cases := []struct {
		name, in, label, diff string
		added, removed        int
	}{
		{"Bash", `{"command":"go test ./...","description":"Run the tests"}`, "Run the tests", "", 0, 0},
		{"Task", `{"description":"Audit the lexer"}`, "", "", 0, 0},
		{"run_command", `{"CommandLine":"git status","toolSummary":"Check the tree"}`, "Check the tree", "", 0, 0},
		{"Edit", `{"file_path":"/a.go","old_string":"a\nb\nc","new_string":"a\nB\nc"}`, "", " a\n-b\n+B\n c", 1, 1},
		{"MultiEdit", `{"file_path":"/a.go","edits":[{"old_string":"a","new_string":"b"},{"old_string":"c","new_string":""}]}`, "", "-a\n+b\n@@\n-c", 1, 2},
		{"edit", `{"filePath":"/a.go","oldString":"x","newString":"y"}`, "", "-x\n+y", 1, 1},
		{"edit_file", `{"Path":"/a.go","Edits":[{"Target":"x","Replacement":"y"}]}`, "", "-x\n+y", 1, 1},
		{"replace_file_content", `{"TargetFile":"/a.go","TargetContent":"x","ReplacementContent":"y\nz"}`, "", "-x\n+y\n+z", 2, 1},
		{"Write", `{"file_path":"/a.go","content":"package a\n\nvar x int\n"}`, "", "+package a\n+\n+var x int", 3, 0},
		{"write_to_file", `{"TargetFile":"/a.go","CodeContent":"x"}`, "", "+x", 1, 0},
		{"Read", `{"file_path":"/a.go","content":"not a write"}`, "", "", 0, 0},
	}
	for _, c := range cases {
		got := NewToolCall(c.name, json.RawMessage(c.in))
		if got.Label != c.label || got.Diff != c.diff || got.Added != c.added || got.Removed != c.removed {
			t.Errorf("%s: label %q diff %q +%d -%d; want %q %q +%d -%d",
				c.name, got.Label, got.Diff, got.Added, got.Removed, c.label, c.diff, c.added, c.removed)
		}
	}
}

func TestPatchToolCallDiff(t *testing.T) {
	one := PatchToolCall("apply_patch", "*** Begin Patch\n*** Update File: a.go\n@@ func A\n x\n-y\n+z\n@@\n-q\n*** End Patch\n")
	if one.Diff != " x\n-y\n+z\n@@\n-q" || one.Added != 1 || one.Removed != 2 {
		t.Errorf("one file: %q +%d -%d", one.Diff, one.Added, one.Removed)
	}
	two := PatchToolCall("apply_patch", "*** Begin Patch\n*** Add File: a.go\n+x\n*** Delete File: b.go\n*** End Patch")
	if two.Diff != "*** a.go\n+x\n*** b.go" || two.Added != 1 || two.Removed != 0 {
		t.Errorf("two files: %q +%d -%d", two.Diff, two.Added, two.Removed)
	}
}

func TestUnifiedDiffKeepsOnlyTheLines(t *testing.T) {
	in := "--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@ func\n a\n--- sql comment\n+b\n\\ No newline at end of file\n@@ -9 +9 @@\n+c\n"
	if got, want := UnifiedDiff(in), " a\n--- sql comment\n+b\n@@\n+c"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSetDiffCountsBeforeItCuts(t *testing.T) {
	var tc ToolCall
	tc.SetDiff(strings.Repeat("+"+strings.Repeat("x", 2*diffLineRunes)+"\n", diffMaxLines+49) + "-gone")
	lines := strings.Split(tc.Diff, "\n")
	if tc.Added != diffMaxLines+49 || tc.Removed != 1 {
		t.Errorf("counted +%d -%d", tc.Added, tc.Removed)
	}
	if len(lines) != diffMaxLines+1 || lines[diffMaxLines] != "… 50 more lines" || len(lines[0]) != diffLineRunes {
		t.Errorf("%d lines, the first %d long, the last %q", len(lines), len(lines[0]), lines[len(lines)-1])
	}
	if tc.SetDiff(""); tc.Diff != "" || tc.Added != 0 || tc.Removed != 0 {
		t.Errorf("an empty diff left %+v", tc)
	}
	if got := TextDiff("", ""); got != "" {
		t.Errorf("diff of two empty texts = %q", got)
	}
}

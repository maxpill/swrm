// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aymanbagabas/go-udiff"
)

const (
	diffMaxLines   = 1000
	diffLineRunes  = 400
	diffContext    = 2
	patchFileStart = "*** "
)

// editKeys name the replaced and the new text of one edit: Claude, OpenCode,
// and agy's two edit tools.
var editKeys = [][2]string{{"old_string", "new_string"}, {"oldString", "newString"},
	{"TargetContent", "ReplacementContent"}, {"Target", "Replacement"}}

// inputDiff is the change a write tool's input describes: its edits, or the
// whole text of a file it wrote.
func inputDiff(in map[string]json.RawMessage) string {
	edits := []map[string]json.RawMessage{in}
	for _, k := range []string{"edits", "Edits", "ReplacementChunks"} {
		var list []map[string]json.RawMessage
		if json.Unmarshal(in[k], &list) == nil {
			edits = append(edits, list...)
		}
	}
	var hunks []string
	for _, e := range edits {
		for _, k := range editKeys {
			before, after := rawText(e[k[0]]), rawText(e[k[1]])
			if before != after {
				hunks = append(hunks, TextDiff(before, after))
				break
			}
		}
	}
	if len(hunks) > 0 {
		return strings.Join(hunks, "\n@@\n")
	}
	for _, k := range []string{"content", "Content", "CodeContent", "new_source"} {
		if text := rawText(in[k]); text != "" {
			return TextDiff("", text)
		}
	}
	return ""
}

func rawText(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// TextDiff is the line diff between two texts, in ToolCall.Diff's form.
func TextDiff(before, after string) string {
	before, after = endLine(before), endLine(after)
	switch {
	case before == after:
		return ""
	case before == "":
		return "+" + strings.ReplaceAll(strings.TrimSuffix(after, "\n"), "\n", "\n+")
	case after == "":
		return "-" + strings.ReplaceAll(strings.TrimSuffix(before, "\n"), "\n", "\n-")
	}
	out, err := udiff.ToUnified("", "", before, udiff.Lines(before, after), diffContext)
	if err != nil {
		return ""
	}
	return UnifiedDiff(out)
}

func endLine(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// UnifiedDiff strips a unified diff down to ToolCall.Diff's form: no file
// headers, hunk headers only between hunks and without their line numbers.
func UnifiedDiff(diff string) string {
	var out []string
	hunks := 0
	for _, l := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		switch {
		case hunks == 0 && (strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ")), strings.HasPrefix(l, `\ `):
		case strings.HasPrefix(l, "@@"):
			if hunks++; len(out) > 0 {
				out = append(out, "@@")
			}
		default:
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// patchDiff is the body of an apply_patch envelope. A file is named only when
// the patch touches several.
func patchDiff(patch string) string {
	named := len(PatchFiles(patch)) > 1
	inside, fresh := false, true
	var out []string
	for _, l := range strings.Split(patch, "\n") {
		if rest, ok := strings.CutPrefix(l, patchFileStart); ok {
			if strings.HasPrefix(rest, "End Patch") {
				break
			}
			_, file, isFile := strings.Cut(rest, " File: ")
			if inside = inside || isFile; isFile && named {
				out = append(out, patchFileStart+strings.TrimSpace(file))
			}
			fresh = true
			continue
		}
		switch {
		case !inside || l == "":
		case strings.HasPrefix(l, "@@"):
			if !fresh {
				out = append(out, "@@")
			}
			fresh = true
		default:
			out, fresh = append(out, l), false
		}
	}
	return strings.Join(out, "\n")
}

// SetDiff records a change: its size, and its text cut to what a reader would
// look at.
func (tc *ToolCall) SetDiff(diff string) {
	tc.Diff, tc.Added, tc.Removed = "", 0, 0
	if diff == "" {
		return
	}
	lines := strings.Split(diff, "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+"):
			tc.Added++
		case strings.HasPrefix(l, "-"):
			tc.Removed++
		}
		if i < diffMaxLines {
			lines[i] = Truncate(l, diffLineRunes)
		}
	}
	if more := len(lines) - diffMaxLines; more > 0 {
		lines = append(lines[:diffMaxLines], fmt.Sprintf("… %d more lines", more))
	}
	tc.Diff = strings.Join(lines, "\n")
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"bytes"
	"cmp"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
)

const toolSummaryRunes = 200

// summaryKeys include Antigravity's capitalised argument names.
var summaryKeys = []string{"command", "cmd", "CommandLine", "file_path", "filePath", "path", "Path", "AbsolutePath",
	"TargetFile", "DirectoryPath", "pattern", "Pattern", "url", "Url", "query", "Query", "description", "task_name", "target"}

var commandKeys = []string{"command", "cmd", "CommandLine"}

var writeTools = map[string]bool{"edit": true, "write": true, "multiedit": true, "notebookedit": true,
	"edit_file": true, "write_file": true, "replace_file_content": true, "write_to_file": true}

var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "fish": true}

// NewToolCall builds the one-line record of a tool invocation from its JSON
// input object. Anything that is not an object yields the name alone.
func NewToolCall(name string, input json.RawMessage) ToolCall {
	tc := ToolCall{Name: name}
	var in map[string]json.RawMessage
	if json.Unmarshal(input, &in) != nil {
		return tc
	}
	for _, k := range summaryKeys {
		if s := rawArg(in[k]); s != "" {
			tc.Summary = oneLine(s)
			if slices.Contains(commandKeys, k) {
				tc.Command = ClipOutput(s)
			}
			break
		}
	}
	if tc.Summary == "" {
		if srv, tool := rawArg(in["ServerName"]), rawArg(in["ToolName"]); tool != "" {
			tc.Summary = oneLine(strings.Trim(srv+"/"+tool, "/"))
		}
	}
	for _, k := range []string{"toolSummary", "description", "summary", "skill", "title"} {
		if s := oneLine(rawArg(in[k])); s != "" && s != tc.Summary {
			tc.Label = s
			break
		}
	}
	tc.Plan, tc.Questions = rawArg(in["plan"]), askedQuestions(in["questions"])
	if writeTools[strings.ToLower(name)] {
		for _, k := range []string{"file_path", "filePath", "notebook_path", "path", "Path", "TargetFile"} {
			if s := rawArg(in[k]); s != "" {
				tc.Files = []string{s}
				break
			}
		}
		tc.SetDiff(inputDiff(in))
	}
	if tc.Summary == "" && tc.Label == "" && len(tc.Files) == 0 && tc.Plan == "" && len(tc.Questions) == 0 {
		tc.Summary = firstArgs(input)
	}
	return tc
}

var secretArg = regexp.MustCompile(`(?i)token|secret|password|passwd|auth|credential|key`)

// firstArgs names a call that matched no known key by its first short scalar
// arguments, as key=value, in the order they were written.
func firstArgs(input json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(input))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	var parts []string
	for dec.More() && len(parts) < 3 {
		kt, err := dec.Token()
		key, ok := kt.(string)
		if err != nil || !ok {
			return strings.Join(parts, " ")
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			break
		}
		if secretArg.MatchString(key) {
			continue
		}
		var val any
		if json.Unmarshal(v, &val) != nil {
			continue
		}
		switch x := val.(type) {
		case string:
			if x = strings.TrimSpace(x); x != "" && len(x) <= 60 && !strings.ContainsAny(x, "\n\r") {
				parts = append(parts, key+"="+x)
			}
		case float64, bool:
			parts = append(parts, key+"="+string(v))
		}
	}
	return Truncate(strings.Join(parts, " "), toolSummaryRunes)
}

func askedQuestions(raw json.RawMessage) []Question {
	var list []struct {
		Question string `json:"question"`
		Title    string `json:"title"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []Question
	for _, q := range list {
		if text := strings.TrimSpace(cmp.Or(q.Question, q.Title)); text != "" {
			out = append(out, Question{Text: text})
		}
	}
	return out
}

// rawArg reads a string argument, or a command given as an argv array.
func rawArg(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var argv []string
	if json.Unmarshal(raw, &argv) != nil || len(argv) == 0 {
		return ""
	}
	if shells[path.Base(argv[0])] && len(argv) > 1 {
		return strings.TrimSpace(argv[len(argv)-1])
	}
	return strings.Join(argv, " ")
}

// oneLine joins a script's meaningful lines with "; ", skipping blanks,
// comments and `set -…` preambles, which say nothing about what ran.
func oneLine(s string) string {
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "set -") {
			continue
		}
		parts = append(parts, l)
	}
	return Truncate(strings.Join(parts, "; "), toolSummaryRunes)
}

const (
	outputHeadRunes = 1500
	outputTailRunes = 500
	// The reader shows outputs in full up to these head and tail bounds.
	readerHeadRunes = 12000
	readerTailRunes = 4000
)

// ClipOutput bounds the output a ToolCall keeps.
func ClipOutput(s string) string { return keepEnds(s, readerHeadRunes, readerTailRunes) }

// TruncateOutput bounds the output a handoff carries.
func TruncateOutput(s string) string { return keepEnds(s, outputHeadRunes, outputTailRunes) }

// keepEnds keeps the start and the end of a tool's output: a failing test
// prints its verdict last, a listing says what it is first.
func keepEnds(s string, head, tail int) string {
	s = strings.TrimSpace(s)
	if len(s) <= head+tail {
		return s
	}
	r := []rune(s)
	if len(r) <= head+tail {
		return s
	}
	return string(r[:head]) + "\n…\n" + string(r[len(r)-tail:])
}

// PatchToolCall is an apply_patch call: Files are the paths its envelope names.
func PatchToolCall(name, patch string) ToolCall {
	tc := FilesToolCall(name, PatchFiles(patch))
	tc.SetDiff(patchDiff(patch))
	return tc
}

// TextToolCall is a call whose only argument is free text, such as a script.
func TextToolCall(name, text string) ToolCall {
	return ToolCall{Name: name, Summary: oneLine(text), Command: ClipOutput(text)}
}

// FilesToolCall is a call known only by the files it wrote.
func FilesToolCall(name string, files []string) ToolCall {
	return ToolCall{Name: name, Files: files, Summary: oneLine(strings.Join(files, ", "))}
}

// PatchFiles lists the paths an apply_patch envelope adds, updates, deletes or moves to.
func PatchFiles(patch string) []string {
	var files []string
	for _, l := range strings.Split(patch, "\n") {
		for _, p := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
			if f, ok := strings.CutPrefix(l, p); ok {
				if f = strings.TrimSpace(f); f != "" {
					files = append(files, f)
				}
			}
		}
	}
	return files
}

// ToolFolder collects Messages while folding tool-only records onto the
// nearest kept turn, so anchors and counts are the same with or without them.
// Tools never land on a "You" turn: what follows a prompt is the reply's work,
// so it waits for the next turn.
type ToolFolder struct {
	msgs []Message
	held []ToolCall
}

// Push keeps m, giving it any held tools — unless m is the user's, in which
// case they go to the turn before it, the last one that could have run them.
func (f *ToolFolder) Push(m Message, tools ...ToolCall) {
	if m.Speaker == "You" && len(f.msgs) > 0 {
		f.flush()
	}
	if n := len(f.msgs); m.Speaker != "You" && n > 0 && f.msgs[n-1].Speaker == "You" {
		f.msgs[n-1].Note = "" // a reply arrived after all
	}
	m.Tools, m.Before = append(append([]ToolCall(nil), f.held...), tools...), len(f.held)
	f.held = nil
	f.msgs = append(f.msgs, m)
}

// Note says why the last turn, when it is the user's, got no reply. It is for
// the reader only; a later reply takes it back.
func (f *ToolFolder) Note(text string) {
	if n := len(f.msgs); n > 0 && f.msgs[n-1].Speaker == "You" && f.msgs[n-1].Note == "" {
		f.msgs[n-1].Note = text
	}
}

// Add folds the tools of a record that is not itself a turn.
func (f *ToolFolder) Add(tools ...ToolCall) {
	if len(tools) == 0 {
		return
	}
	if n := len(f.msgs); n > 0 && f.msgs[n-1].Speaker != "You" {
		f.msgs[n-1].Tools = append(f.msgs[n-1].Tools, tools...)
		return
	}
	f.held = append(f.held, tools...)
}

func (f *ToolFolder) flush() {
	if n := len(f.msgs); n > 0 && len(f.held) > 0 {
		f.msgs[n-1].Tools = append(f.msgs[n-1].Tools, f.held...)
		f.held = nil
	}
}

// Messages returns the turns; tools still held (a session that ends mid-work)
// go to the last turn.
func (f *ToolFolder) Messages() []Message {
	f.flush()
	return f.msgs
}

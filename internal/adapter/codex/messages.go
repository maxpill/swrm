// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Messages returns the conversation as ordered, speaker-attributed turns,
// preserving each message's own formatting.
//
// The typed event stream is preferred: the response_item stream also carries
// the AGENTS.md dump, environment_context and retained instruction blocks,
// which are not conversation. Rollouts without user events (the legacy format)
// fall back to response_items filtered for injected context.
func (a *Adapter) Messages(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	return sessionMessages(ctx, s, true)
}

func sessionMessages(ctx context.Context, s adapter.Session, tools bool) ([]adapter.Message, error) {
	if db, ok := historyDB(s); ok {
		return historyMessages(ctx, db, s.ID, tools)
	}
	return readRollout(ctx, s.SourcePath, tools)
}

// readRollout reads a rollout's turns; without tools it decodes only the
// message records, skipping the tool output most of a long rollout is.
func readRollout(ctx context.Context, path string, tools bool) ([]adapter.Message, error) {
	r := rolloutReader{tools: tools, outputs: map[string]string{}, wrappers: map[string]int{}, ends: map[string]int{}, running: map[string]bool{}}
	if err := adapter.EachLine(ctx, path, r.read); err != nil {
		return nil, err
	}
	return r.messages(), nil
}

// entry is a turn or a tool call, in file order, folded once the stream is known.
type entry struct {
	msg   *adapter.Message
	event bool
	tool  adapter.ToolCall
	// callID pairs a response_item call with its output, which comes later.
	callID string
	// wrapper is a code-mode exec call, whose commands item_completed may also record.
	wrapper bool
	// completed is a tool item_completed recorded.
	completed bool
	// streamed: an imported tool call, written into both message streams.
	streamed bool
}

type rolloutReader struct {
	tools bool
	// outputs maps call_id to its truncated output; wrappers holds the
	// call_ids of exec wrappers, as 1 + their entry.
	outputs  map[string]string
	wrappers map[string]int
	// ends is len(entries) when a wrapper's output landed; running holds the
	// wrappers whose output only said the script was still running.
	// lastCompleted is 1 + the newest completed tool's entry.
	lastCompleted int
	ends          map[string]int
	running       map[string]bool
	entries       []entry
	// userEvent: a user turn was kept from the event stream, so it is the one read.
	userEvent bool
	// twin is the last event turn; a response_item on the next line holding
	// the same message is its twin.
	twin struct {
		at, line int
		turn     turn
	}
	// pending is, per stream (items, events), 1 + the entry of the imported
	// call awaiting its result; 0 when none is.
	pending [2]int
}

// read takes one line. A rollout's message payload carries no id of its own,
// so a record is addressed by its line position — 0-based, counting every
// line in the file, not only the ones that survive as turns.
func (r *rolloutReader) read(n int, line []byte) {
	isTool := r.tools && hasToolMarker(line)
	ct := completedType(line)
	if !r.tools && !isCompletedMessage(ct) {
		ct = ""
	}
	if r.tools && bytes.Contains(line, outputMarker) {
		r.output(line)
		return
	}
	if !isTool && ct == "" && !hasMarker(line) {
		return
	}
	var l rolloutLine
	if json.Unmarshal(line, &l) != nil {
		return
	}
	if isTool {
		if tc, ok := toolCall(l); ok {
			e := entry{tool: tc, callID: callID(l), wrapper: isExecWrapper(l)}
			if e.wrapper {
				r.wrappers[e.callID] = len(r.entries) + 1
			}
			r.entries = append(r.entries, e)
			return
		}
	}
	if r.tools && ct != "" && ct != "UserMessage" && ct != "AgentMessage" {
		if tc, ok := completedTool(l); ok {
			r.entries = append(r.entries, entry{tool: tc, completed: true})
			r.lastCompleted = len(r.entries)
			return
		}
	}
	t, ok := recordTurn(l)
	if !ok {
		return
	}
	if n == r.twin.line+1 && t.twinOf(r.twin.turn) {
		// The anchor moves to the twin, so a fork cut here keeps the
		// response_item Codex rebuilds the model's history from.
		r.entries[r.twin.at].msg.Anchor = fmt.Sprintf("line:%d", n)
	}
	if t.role == "assistant" && r.imported(t) {
		return
	}
	text := t.shown()
	if text == "" {
		return
	}
	at, _ := time.Parse(time.RFC3339, l.Timestamp)
	speaker := "You"
	if t.role == "assistant" {
		speaker = "Codex"
	}
	r.entries = append(r.entries, entry{event: t.event,
		msg: &adapter.Message{Speaker: speaker, Text: text, At: at, Anchor: fmt.Sprintf("line:%d", n)}})
	if t.event {
		r.userEvent = r.userEvent || t.role == "user"
		r.twin.at, r.twin.line, r.twin.turn = len(r.entries)-1, n, t
	}
}

// imported folds an import's marker message into a tool call or its result.
func (r *rolloutReader) imported(t turn) bool {
	tc, output, kind := importedTool(t.text)
	stream := 0
	if t.event {
		stream = 1
	}
	switch kind {
	case importCall:
		r.entries = append(r.entries, entry{tool: tc, event: t.event, streamed: true})
		r.pending[stream] = len(r.entries)
	case importResult:
		if i := r.pending[stream]; i > 0 {
			r.entries[i-1].tool.Output = adapter.ClipOutput(output)
		}
		r.pending[stream] = 0
	}
	return kind != importNone
}

func (r *rolloutReader) messages() []adapter.Message {
	var f adapter.ToolFolder
	for i, e := range r.entries {
		switch {
		case e.msg != nil:
			if e.event == r.userEvent {
				f.Push(*e.msg)
			}
		case e.streamed && e.event != r.userEvent:
		case e.wrapper && r.hidden(i):
		default:
			if e.callID != "" {
				e.tool.Output = r.outputs[e.callID]
				e.tool.Failed = e.tool.Failed || (e.wrapper && strings.HasPrefix(e.tool.Output, "Script failed"))
			}
			f.Add(e.tool)
		}
	}
	return f.Messages()
}

// hidden reports whether the exec wrapper at entry i only repeats tool items
// item_completed recorded, or is still running (its items come later).
func (r *rolloutReader) hidden(i int) bool {
	id := r.entries[i].callID
	if r.running[id] {
		return true
	}
	end, ok := r.ends[id]
	if !ok {
		end = len(r.entries)
	}
	for _, e := range r.entries[i+1 : max(i+1, end)] {
		if e.completed {
			return true
		}
	}
	return false
}

var toolMarkers = [][]byte{[]byte(`"function_call"`), []byte(`"custom_tool_call"`), []byte(`"local_shell_call"`)}

func hasToolMarker(line []byte) bool {
	for _, mk := range toolMarkers {
		if bytes.Contains(line, mk) {
			return true
		}
	}
	return false
}

type toolItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Input     string `json:"input"`
	Action    struct {
		Command json.RawMessage `json:"command"`
	} `json:"action"`
}

// jsUnescape undoes the escapes of a JS string literal that matter to a patch envelope.
var jsUnescape = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\t`, "\t", `\"`, `"`)

// toolCall reads a function_call, custom_tool_call or local_shell_call
// response item; arguments is a JSON string holding the real object.
func toolCall(l rolloutLine) (adapter.ToolCall, bool) {
	if l.Type != "response_item" {
		return adapter.ToolCall{}, false
	}
	var it toolItem
	if json.Unmarshal(l.Payload, &it) != nil {
		return adapter.ToolCall{}, false
	}
	switch it.Type {
	case "function_call":
		if it.Name == "" {
			return adapter.ToolCall{}, false
		}
		if it.Name == "apply_patch" {
			var args struct{ Input, Patch string }
			_ = json.Unmarshal([]byte(it.Arguments), &args)
			return adapter.PatchToolCall(it.Name, args.Input+"\n"+args.Patch), true
		}
		return adapter.NewToolCall(it.Name, json.RawMessage(it.Arguments)), true
	case "custom_tool_call":
		if it.Name == "apply_patch" {
			return adapter.PatchToolCall(it.Name, it.Input), true
		}
		if strings.Contains(it.Input, "tools.apply_patch(") {
			// The envelope is usually a JS string literal, its newlines escaped.
			return adapter.PatchToolCall("apply_patch", jsUnescape.Replace(it.Input)), true
		}
		if tc, ok := jsToolCall(it.Input); ok {
			return tc, true
		}
		return adapter.TextToolCall(it.Name, it.Input), it.Name != ""
	case "local_shell_call":
		return adapter.NewToolCall("local_shell", append(append([]byte(`{"command":`), it.Action.Command...), '}')), true
	}
	return adapter.ToolCall{}, false
}

// jsCallRe matches the first call in Codex's JS `exec` wrapper, e.g.
// `await tools.exec_command({cmd:"ls -la",…})`, capturing the tool and its
// first string argument.
var jsCallRe = regexp.MustCompile(`tools\.(\w+)\(\{\s*\w+\s*:\s*"((?:[^"\\]|\\.)*)"`)

func jsToolCall(input string) (adapter.ToolCall, bool) {
	m := jsCallRe.FindStringSubmatch(input)
	if m == nil {
		return adapter.ToolCall{}, false
	}
	arg, err := strconv.Unquote(`"` + m[2] + `"`)
	if err != nil {
		arg = m[2]
	}
	return adapter.TextToolCall(m[1], arg), true
}

var (
	outputMarker = []byte(`_call_output"`)
	callIDKey    = []byte(`"call_id":"`)
)

// output records a call's truncated output. A wrapper's is not decoded once a
// tool item followed its call: it is hidden and repeats that item's output.
func (r *rolloutReader) output(line []byte) {
	if w := r.wrappers[sniffCallID(line)]; w > 0 && r.lastCompleted > w {
		return
	}
	var l rolloutLine
	if json.Unmarshal(line, &l) != nil || l.Type != "response_item" {
		return
	}
	var it struct {
		Type   string          `json:"type"`
		CallID string          `json:"call_id"`
		Output json.RawMessage `json:"output"`
	}
	if json.Unmarshal(l.Payload, &it) != nil || it.CallID == "" || !strings.HasSuffix(it.Type, "_call_output") {
		return
	}
	if text := outputText(it.Output); text != "" {
		r.outputs[it.CallID] = adapter.ClipOutput(text)
		if r.wrappers[it.CallID] > 0 {
			r.ends[it.CallID] = len(r.entries)
			if strings.HasPrefix(text, "Script running") {
				r.running[it.CallID] = true
			}
		}
	}
}

// sniffCallID reads the call_id Codex writes ahead of the output, "" when it
// is not in the line's head.
func sniffCallID(line []byte) string {
	head := line[:min(len(line), 512)]
	i := bytes.Index(head, callIDKey)
	if i < 0 {
		return ""
	}
	rest := head[i+len(callIDKey):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return string(rest[:j])
}

// outputText reads an output that is a string, a list of text parts, or an
// object carrying either as "content".
func outputText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var parts []contentPart
	if json.Unmarshal(raw, &parts) == nil {
		var texts []string
		for _, p := range parts {
			if p.Text != "" {
				texts = append(texts, p.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	var obj struct{ Content json.RawMessage }
	if json.Unmarshal(raw, &obj) == nil && len(obj.Content) > 0 {
		return outputText(obj.Content)
	}
	return ""
}

// isExecWrapper is the code-mode exec tool, a JS script that runs the real tools.
func isExecWrapper(l rolloutLine) bool {
	var it toolItem
	return json.Unmarshal(l.Payload, &it) == nil && it.Type == "custom_tool_call" && it.Name == "exec"
}

func callID(l rolloutLine) string {
	var it toolItem
	_ = json.Unmarshal(l.Payload, &it)
	return it.CallID
}

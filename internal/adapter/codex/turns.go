// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// turn is one conversational record of a rollout. Every message is written
// twice — as a typed event (user_message/agent_message, or item_completed
// UserMessage/AgentMessage since 0.16x) and as a response_item — and a reader
// takes one stream, never both.
type turn struct {
	role  string
	text  string
	event bool
	// noisy: a user record that also carries injected context (a
	// response_item, or an item_completed one, which imports fill with
	// another CLI's slash-command echoes), so it counts only once it passes
	// the noise filter. user_message events hold only what was typed.
	noisy bool
	// plan: its response_item wraps the same text in <proposed_plan>.
	plan bool
}

// twinOf reports whether t is the response_item of the event turn ev.
func (t turn) twinOf(ev turn) bool {
	want := ev.text
	if ev.plan {
		want = "<proposed_plan>\n" + want + "\n</proposed_plan>"
	}
	return !t.event && t.role == ev.role && t.text == want
}

// recordTurn reads a typed event or a response_item message.
func recordTurn(l rolloutLine) (turn, bool) {
	if l.Type != "event_msg" {
		role, text := itemMessage(l)
		return turn{role: role, text: text, noisy: role == "user"}, role != ""
	}
	var ev eventMsg
	if json.Unmarshal(l.Payload, &ev) != nil {
		return turn{}, false
	}
	switch ev.Type {
	case "user_message":
		return turn{role: "user", text: strings.TrimSpace(ev.Message), event: true}, true
	case "agent_message":
		return turn{role: "assistant", text: strings.TrimSpace(ev.Message), event: true}, true
	case "item_completed":
		var it completedItem
		if json.Unmarshal(ev.Item, &it) != nil {
			return turn{}, false
		}
		switch it.Type {
		case "UserMessage":
			return turn{role: "user", text: messageText(it.Content), event: true, noisy: true}, true
		case "AgentMessage":
			return turn{role: "assistant", text: messageText(it.Content), event: true}, true
		case "Plan":
			return turn{role: "assistant", text: strings.TrimSpace(it.Text), event: true, plan: true}, true
		}
	}
	return turn{}, false
}

// shown is what a turn displays, "" when the record is not a turn: empty, or
// a user record that is only injected context.
func (t turn) shown() string {
	if t.text == "" {
		return ""
	}
	if t.role == "user" {
		text := replyAnswers(t.text)
		if t.noisy && adapter.IsNoisePrompt(text) {
			return ""
		}
		return text
	}
	if _, _, kind := importedTool(t.text); kind != importNone {
		return ""
	}
	return t.text
}

// prompt reports whether the turn may name the conversation: a reply to the
// agent's question never does.
func (t turn) prompt() bool {
	return t.role == "user" && t.text != "" && !adapter.IsNoisePrompt(t.text)
}

const (
	replyOpen  = "<send_user_message_question_reply>"
	replyClose = "</send_user_message_question_reply>"
)

// replyAnswers turns the user's answers to the agent's questions, which Codex
// records as one tagged JSON block, into what the user chose. Anything else is
// returned as it is.
func replyAnswers(text string) string {
	body, ok := strings.CutPrefix(strings.TrimSpace(text), replyOpen)
	if !ok {
		return text
	}
	body, ok = strings.CutSuffix(body, replyClose)
	if !ok {
		return text
	}
	var replies []struct {
		Answer string `json:"answer"`
	}
	if json.Unmarshal([]byte(body), &replies) != nil {
		return text
	}
	var out []string
	for _, r := range replies {
		if a := strings.TrimSpace(r.Answer); a != "" {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return text
	}
	return strings.Join(out, "\n\n")
}

type importKind int

const (
	importNone importKind = iota
	importCall
	importResult
	importNotice
)

const (
	importCallOpen    = "[external_agent_tool_call: "
	importCallClose   = "[/external_agent_tool_call]"
	importResultOpen  = "[external_agent_tool_result"
	importResultClose = "[/external_agent_tool_result]"
	// importedNotice ends a Codex Desktop import; nobody said it.
	importedNotice = "<EXTERNAL SESSION IMPORTED>"
)

// importedTool reads an assistant message of a Codex Desktop import that is
// not prose: a tool call or result of the imported conversation, written as
// marker text, or the closing notice. A result's output is returned as it is.
func importedTool(text string) (adapter.ToolCall, string, importKind) {
	text = strings.TrimSpace(text)
	if text == importedNotice {
		return adapter.ToolCall{}, "", importNotice
	}
	if !strings.HasPrefix(text, "[external_agent_tool_") {
		return adapter.ToolCall{}, "", importNone
	}
	head, body, _ := strings.Cut(text, "\n")
	switch {
	case strings.HasPrefix(head, importResultOpen) && strings.HasSuffix(head, "]") && strings.HasSuffix(text, importResultClose):
		return adapter.ToolCall{}, strings.TrimSpace(strings.TrimSuffix(body, importResultClose)), importResult
	case strings.HasPrefix(head, importCallOpen) && strings.HasSuffix(head, "]") && strings.HasSuffix(text, importCallClose):
		name := strings.TrimSuffix(strings.TrimPrefix(head, importCallOpen), "]")
		return importedCall(name, strings.TrimSuffix(body, importCallClose)), "", importCall
	}
	return adapter.ToolCall{}, "", importNone
}

// importedCall reads the fields the importer writes: a "description:" line,
// then "command:" running to the end for a shell, "file:" for a file tool, or
// "input:" holding any other tool's JSON arguments.
func importedCall(name, body string) adapter.ToolCall {
	args := map[string]string{}
	rest := strings.TrimSpace(body)
	if after, ok := strings.CutPrefix(rest, "description: "); ok {
		args["description"], rest, _ = strings.Cut(after, "\n")
	}
	if cmd, ok := strings.CutPrefix(rest, "command: "); ok {
		args["command"] = cmd
	} else if file, ok := strings.CutPrefix(rest, "file: "); ok {
		args["file_path"], _, _ = strings.Cut(file, "\n")
	} else if in, ok := strings.CutPrefix(rest, "input: "); ok {
		if json.Valid([]byte(in)) {
			return adapter.NewToolCall(name, json.RawMessage(in))
		}
		return adapter.TextToolCall(name, in)
	}
	raw, _ := json.Marshal(args)
	return adapter.NewToolCall(name, raw)
}

var (
	completedMarker = []byte(`"item_completed"`)
	itemTypeKey     = []byte(`"item":{"type":"`)
)

// completedType is the item type of an item_completed event, read without
// decoding the record: "" for any other line, "?" when the item does not open
// with its type (swrm's own seeds sort their keys) and only decoding can tell.
func completedType(line []byte) string {
	if !bytes.Contains(line, completedMarker) {
		return ""
	}
	head := line[:min(len(line), 512)]
	i := bytes.Index(head, itemTypeKey)
	if i < 0 {
		return "?"
	}
	rest := head[i+len(itemTypeKey):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return "?"
	}
	return string(rest[:j])
}

// isCompletedMessage: the line may hold an item_completed user or agent turn.
func isCompletedMessage(typ string) bool {
	return typ == "UserMessage" || typ == "AgentMessage" || typ == "Plan" || typ == "?"
}

// completedItem is an item_completed item, or a thread history item (types
// in lowerCamel): a message, a plan or a tool Codex ran.
type completedItem struct {
	Type    string          `json:"type"`
	Content []contentPart   `json:"content"`
	Text    string          `json:"text"`
	Command json.RawMessage `json:"command"`
	Status  string          `json:"status"`
	Output  string          `json:"aggregated_output"`
	// HistoryOutput is the thread history's name for Output.
	HistoryOutput string          `json:"aggregatedOutput"`
	Changes       json.RawMessage `json:"changes"`
	Tool          string          `json:"tool"`
	Arguments     json.RawMessage `json:"arguments"`
	Result        json.RawMessage `json:"result"`
	Error         json.RawMessage `json:"error"`
	Kind          string          `json:"kind"`
	Query         string          `json:"query"`
	Path          string          `json:"path"`
	Results       json.RawMessage `json:"results"`
	AgentPath     string          `json:"agentPath"`
	SavedPath     string          `json:"savedPath"`
	Prompt        string          `json:"revisedPrompt"`
}

type searchResult struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// searchOutput is one "title — url" line per result; titles and urls come
// from the web, so control characters are stripped.
func searchOutput(raw json.RawMessage) string {
	var results []searchResult
	_ = json.Unmarshal(raw, &results)
	var lines []string
	for _, r := range results {
		title := adapter.StripControls(strings.Join(strings.Fields(r.Title), " "))
		url := adapter.StripControls(strings.TrimSpace(r.URL))
		switch {
		case title != "" && url != "":
			lines = append(lines, title+" — "+url)
		case title+url != "":
			lines = append(lines, title+url)
		}
	}
	return adapter.ClipOutput(strings.Join(lines, "\n"))
}

func (it completedItem) webSearch() adapter.ToolCall {
	tc := adapter.TextToolCall("web_search", it.Query)
	tc.Output = searchOutput(it.Results)
	return tc
}

// completedTool reads an item_completed tool item.
func completedTool(l rolloutLine) (adapter.ToolCall, bool) {
	var ev eventMsg
	if l.Type != "event_msg" || json.Unmarshal(l.Payload, &ev) != nil || ev.Type != "item_completed" {
		return adapter.ToolCall{}, false
	}
	var it completedItem
	if json.Unmarshal(ev.Item, &it) != nil {
		return adapter.ToolCall{}, false
	}
	return it.toolCall()
}

func (it completedItem) toolCall() (adapter.ToolCall, bool) {
	switch it.Type {
	case "CommandExecution", "commandExecution":
		tc := adapter.NewToolCall("exec_command", append(append([]byte(`{"command":`), commandArgv(it.Command)...), '}'))
		tc.Output = adapter.ClipOutput(it.Output + it.HistoryOutput)
		tc.Failed = it.Status == "failed"
		return tc, true
	case "FileChange", "fileChange":
		files, diff := fileChanges(it.Changes)
		tc := adapter.FilesToolCall("apply_patch", files)
		tc.SetDiff(diff)
		tc.Failed = it.Status == "failed"
		return tc, true
	case "McpToolCall", "mcpToolCall":
		tc := adapter.NewToolCall(it.Tool, it.Arguments)
		tc.Output = adapter.ClipOutput(toolResult(it.Result, it.Error))
		tc.Failed = it.Status == "failed"
		return tc, it.Tool != ""
	case "Extension":
		return it.webSearch(), it.Kind == "web.search"
	case "webSearch":
		return it.webSearch(), true
	case "subAgentActivity":
		// A rollout records the spawn_agent call itself.
		return adapter.TextToolCall("spawn_agent", it.AgentPath), it.Kind == "started"
	case "imageGeneration", "ImageGeneration":
		tc := adapter.TextToolCall("generate_image", strings.TrimPrefix(it.SavedPath, "file://"))
		tc.Label = adapter.Truncate(strings.Join(strings.Fields(it.Prompt), " "), 80)
		return tc, it.SavedPath != ""
	case "ImageView", "imageView":
		return adapter.TextToolCall("view_image", strings.TrimPrefix(it.Path, "file://")), true
	}
	return adapter.ToolCall{}, false
}

// commandArgv is a command as an argv array: the thread history keeps the
// command line Codex ran, which is split back into words.
func commandArgv(raw json.RawMessage) json.RawMessage {
	var line string
	if json.Unmarshal(raw, &line) != nil {
		return raw
	}
	words, ok := shellWords(line)
	if !ok {
		return raw
	}
	argv, _ := json.Marshal(words)
	return argv
}

// fileChange is one file of a FileChange: a rollout says add, update or delete
// beside the text or the diff, the thread history keeps both under diff.
type fileChange struct {
	Path    string          `json:"path"`
	Type    string          `json:"type"`
	Kind    json.RawMessage `json:"kind"`
	Content string          `json:"content"`
	Unified string          `json:"unified_diff"`
	Diff    string          `json:"diff"`
}

func (c fileChange) diff() string {
	var kind struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(c.Kind, &kind)
	switch c.Type + kind.Type {
	case "add":
		return adapter.TextDiff("", c.Content+c.Diff)
	case "delete":
		return adapter.TextDiff(c.Content+c.Diff, "")
	}
	return adapter.UnifiedDiff(c.Unified + c.Diff)
}

// fileChanges reads a FileChange's paths and diff: an object keyed by path, or
// the thread history's list. A file is named in the diff only beside others.
func fileChanges(raw json.RawMessage) (files []string, diff string) {
	var list []fileChange
	if json.Unmarshal(raw, &list) != nil {
		var byPath map[string]fileChange
		_ = json.Unmarshal(raw, &byPath)
		for _, p := range slices.Sorted(maps.Keys(byPath)) {
			c := byPath[p]
			c.Path = p
			list = append(list, c)
		}
	}
	var parts []string
	for _, c := range list {
		if c.Path == "" {
			continue
		}
		if !slices.Contains(files, c.Path) {
			files = append(files, c.Path)
		}
		d := c.diff()
		if d != "" && len(list) > 1 {
			d = "*** " + c.Path + "\n" + d
		}
		if d != "" {
			parts = append(parts, d)
		}
	}
	return files, strings.Join(parts, "\n")
}

// toolResult is an MCP call's result text, else its error.
func toolResult(result, errRaw json.RawMessage) string {
	if text := outputText(result); text != "" {
		return text
	}
	if text := outputText(errRaw); text != "" {
		return text
	}
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(errRaw, &e)
	return e.Message
}

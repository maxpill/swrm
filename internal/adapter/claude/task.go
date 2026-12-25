// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"encoding/json"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// TaskCommand runs one turn headless. Reading is enforced by the tool list:
// a permission mode still runs every command the user's settings allow.
func (a *Adapter) TaskCommand(o adapter.TaskOptions) (process.Spec, error) {
	bin, _ := a.binary()
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-prompts", "none"}
	switch o.Access {
	case adapter.Full:
		args = append(args, "--dangerously-skip-permissions")
	case adapter.Write:
		args = append(args, "--permission-mode", "acceptEdits")
	default:
		args = append(args, "--tools", "Read,Grep,Glob", "--strict-mcp-config")
	}
	if o.SessionID != "" {
		args = append(args, "--resume", o.SessionID)
	}
	return process.Spec{Cmd: bin, Args: args, Dir: o.Dir}, nil
}

type taskLine struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	Parent    string `json:"parent_tool_use_id"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Subtype string   `json:"subtype"`
	IsError bool     `json:"is_error"`
	Result  string   `json:"result"`
	Errors  []string `json:"errors"`
}

func (a *Adapter) ParseTaskEvent(line []byte) adapter.TaskEvent {
	var l taskLine
	if json.Unmarshal(line, &l) != nil || l.Parent != "" {
		return adapter.TaskEvent{}
	}
	ev := adapter.TaskEvent{SessionID: l.SessionID}
	switch l.Type {
	case "assistant":
		var blocks []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		_ = json.Unmarshal(l.Message.Content, &blocks)
		for _, b := range blocks {
			switch b.Type {
			case "text":
				ev.Text += b.Text
			case "tool_use":
				tc := adapter.NewToolCall(b.Name, b.Input)
				ev.Tool = &tc
			}
		}
	case "result":
		ev.Done, ev.Result = true, l.Result
		if l.IsError || l.Subtype != "success" {
			if ev.Err = strings.Join(append(l.Errors, l.Result), "\n"); strings.TrimSpace(ev.Err) == "" {
				ev.Err = l.Subtype
			}
		}
	}
	return ev
}

var _ adapter.TaskRunner = (*Adapter)(nil)

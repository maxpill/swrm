// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"encoding/json"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// readOnlySettings holds a task to reading: --mode plan only asks the model,
// a deny rule refuses the call, a sub-agent's too.
const readOnlySettings = `{"permissions":{"deny":["command(*)","write_file(*)","edit_file(*)","mcp(*)"]}}`

// TaskCommand runs one turn headless; without -p agy reads the prompt on stdin.
func (a *Adapter) TaskCommand(o adapter.TaskOptions) (process.Spec, error) {
	bin, _ := a.binary()
	args := []string{"--output-format", "stream-json"}
	switch o.Access {
	case adapter.Full:
		// Without a server of its own the turn may start the shared one, which
		// delegate would then stop with the turn's process group.
		args = append(args, "--no-server", "--dangerously-skip-permissions")
	case adapter.Write:
		args = append(args, "--mode", "accept-edits")
	default:
		args = append(args, "--mode", "plan", "--settings", readOnlySettings)
	}
	if o.SessionID != "" {
		args = append(args, "--conversation", o.SessionID)
	}
	return process.Spec{Cmd: bin, Args: args, Dir: o.Dir}, nil
}

func (a *Adapter) ParseTaskEvent(line []byte) adapter.TaskEvent {
	var l struct {
		Event          string `json:"event"`
		ConversationID string `json:"conversation_id"`
		Step           struct {
			ConversationID string `json:"conversation_id"`
			State          string `json:"state"`
			Type           string `json:"step_type"`
			ToolInfo       struct {
				Name       string          `json:"name"`
				Parameters json.RawMessage `json:"parameters"`
			} `json:"tool_info"`
		} `json:"step_update"`
		Result struct {
			ConversationID string `json:"conversation_id"`
			Status         string `json:"status"`
			Response       string `json:"response"`
			Error          string `json:"error"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &l) != nil {
		return adapter.TaskEvent{}
	}
	switch l.Event {
	case "init":
		return adapter.TaskEvent{SessionID: l.ConversationID}
	case "step_update":
		ev := adapter.TaskEvent{SessionID: l.Step.ConversationID}
		if l.Step.Type == "tool" && l.Step.State != "ACTIVE" {
			tc := adapter.NewToolCall(l.Step.ToolInfo.Name, l.Step.ToolInfo.Parameters)
			ev.Tool = &tc
		}
		return ev
	case "result":
		r := l.Result
		ev := adapter.TaskEvent{SessionID: r.ConversationID, Done: true, Result: r.Response}
		if r.Status != "SUCCESS" {
			if ev.Err = r.Error; ev.Err == "" {
				ev.Err = "agy ended with status " + r.Status
			}
		}
		return ev
	}
	return adapter.TaskEvent{}
}

var _ adapter.TaskRunner = (*Adapter)(nil)

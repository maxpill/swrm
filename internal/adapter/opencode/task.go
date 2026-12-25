// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// TaskCommand runs one turn headless. OpenCode has no switch that holds a turn
// to reading, so only full access is offered; --auto still refuses what the
// permission map denies. --standalone keeps the turn off the shared background
// server, which would outlive it.
func (a *Adapter) TaskCommand(o adapter.TaskOptions) (process.Spec, error) {
	if o.Access != adapter.Full {
		return process.Spec{}, adapter.ErrNotSupported
	}
	bin, _ := a.binary()
	m, err := major(context.Background(), bin, "")
	if err != nil {
		return process.Spec{}, err
	}
	if m < 2 {
		return process.Spec{}, fmt.Errorf("a task needs OpenCode 2, this is %d: %w", m, adapter.ErrNotSupported)
	}
	args := []string{"run", "--standalone", "--auto", "--format", "json"}
	if o.SessionID != "" {
		args = append(args, "--session", o.SessionID)
	}
	return process.Spec{Cmd: bin, Args: args, Dir: o.Dir}, nil
}

func (a *Adapter) ParseTaskEvent(line []byte) adapter.TaskEvent {
	var l struct {
		Type      string `json:"type"`
		SessionID string `json:"sessionID"`
		Part      struct {
			Text   string `json:"text"`
			Tool   string `json:"tool"`
			Reason string `json:"reason"`
			State  struct {
				Input json.RawMessage `json:"input"`
			} `json:"state"`
		} `json:"part"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &l) != nil {
		return adapter.TaskEvent{}
	}
	ev := adapter.TaskEvent{SessionID: l.SessionID}
	switch l.Type {
	case "text":
		ev.Text = l.Part.Text
	case "tool_use":
		tc := adapter.NewToolCall(l.Part.Tool, l.Part.State.Input)
		ev.Tool = &tc
	case "step_finish":
		ev.Done = l.Part.Reason != "tool-calls"
	case "error":
		if ev.Done, ev.Err = true, l.Error.Message; ev.Err == "" {
			ev.Err = "opencode failed: " + l.Error.Type
		}
	}
	return ev
}

var _ adapter.TaskRunner = (*Adapter)(nil)

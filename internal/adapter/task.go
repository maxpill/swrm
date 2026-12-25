// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import "github.com/maxpill/swrm/internal/process"

// Access is what a task may do.
type Access int

const (
	// ReadOnly is held by the CLI's own enforcement, never by an instruction
	// to the model.
	ReadOnly Access = iota
	// Write lets the agent change files in the folder.
	Write
	// Full also answers every permission prompt with yes. Only a loop, which a
	// person starts, asks for it; swrm's guard hook still judges each command.
	Full
)

// TaskOptions is one delegated turn. Env is the launch env the command will run in.
type TaskOptions struct {
	Dir       string
	SessionID string
	Access    Access
	Env       []string
}

// TaskEvent is what one line of a task's output says; a field it does not say
// is blank. Done ends the turn, with Err when it failed. Result is the whole
// answer where the CLI repeats it at the end; otherwise it is the last Text.
type TaskEvent struct {
	SessionID string
	Text      string
	Tool      *ToolCall
	Done      bool
	Result    string
	Err       string
}

// TaskRunner runs one turn headless and keeps its session, so it can be
// continued. The prompt goes on stdin. TaskCommand returns ErrNotSupported for an
// access the CLI cannot be held to.
type TaskRunner interface {
	TaskCommand(o TaskOptions) (process.Spec, error)
	ParseTaskEvent(line []byte) TaskEvent
}

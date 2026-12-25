// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import "github.com/maxpill/swrm/internal/process"

// TaskOptions is one delegated turn. Env is the launch env the command will run in.
type TaskOptions struct {
	Dir       string
	SessionID string
	Write     bool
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
// continued. The prompt goes on stdin. Without Write the CLI must be held to
// reading by its own enforcement, never by an instruction to the model.
type TaskRunner interface {
	TaskCommand(o TaskOptions) (process.Spec, error)
	ParseTaskEvent(line []byte) TaskEvent
}

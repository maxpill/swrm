// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Messages returns the conversation as ordered, speaker-attributed turns.
// Sessions the database lacks are read from OpenCode's file storage: one JSON file per message,
// and each message's text in part files under storage/part/<messageID>/.
func (a *Adapter) Messages(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	if path, ok := databaseFile(s); ok {
		msgs, err := a.databaseMessages(ctx, path, s.ID)
		if err != nil {
			return nil, err
		}
		if len(msgs) > 0 {
			return msgs, nil
		}
	}

	dataDir := a.dataDirOf(s)
	msgDir := filepath.Join(dataDir, "storage", "message", s.ID)
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var files []messageFile
	for _, e := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(msgDir, e.Name()))
		if err != nil {
			continue
		}
		var m messageFile
		if json.Unmarshal(data, &m) == nil && m.ID != "" {
			files = append(files, m)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Time.Created < files[j].Time.Created })

	var fold adapter.ToolFolder
	for _, m := range files {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		text, tools := a.partsRich(dataDir, m.ID)
		if text == "" {
			fold.Add(tools...)
			continue
		}
		speaker := "You"
		if m.Role == "assistant" {
			speaker = "Assistant"
			if m.modelID() != "" {
				speaker = adapter.ShortModel(m.modelID())
			}
		}
		fold.Push(adapter.Message{
			Speaker: speaker,
			Text:    text,
			At:      time.UnixMilli(m.Time.Created),
			Anchor:  m.ID,
		}, tools...)
	}
	return fold.Messages(), nil
}

// toolPart is a tool or patch part, decoded only by Messages.
type toolPart struct {
	Tool  string   `json:"tool"`
	Files []string `json:"files"`
	State struct {
		Status   string          `json:"status"`
		Input    json.RawMessage `json:"input"`
		Output   json.RawMessage `json:"output"`
		Error    json.RawMessage `json:"error"`
		Metadata toolMetadata    `json:"metadata"`
	} `json:"state"`
}

type toolMetadata struct {
	Exit    json.RawMessage `json:"exit"`
	Answers json.RawMessage `json:"answers"` // the options picked, per question
}

// apply marks a command that exited non-zero failed and fills in the answers.
func (m toolMetadata) apply(tc *adapter.ToolCall) {
	var exit int
	_ = json.Unmarshal(m.Exit, &exit)
	tc.Failed = exit != 0
	var answers [][]string
	_ = json.Unmarshal(m.Answers, &answers)
	for i := range min(len(answers), len(tc.Questions)) {
		tc.Questions[i].Answer = strings.Join(answers[i], ", ")
	}
}

// toolCall is the call a tool or patch part records; ok is false for other parts.
func toolCall(raw []byte, typ string) (adapter.ToolCall, bool) {
	if typ != "tool" && typ != "patch" {
		return adapter.ToolCall{}, false
	}
	var p toolPart
	if json.Unmarshal(raw, &p) != nil {
		return adapter.ToolCall{}, false
	}
	if typ == "patch" {
		return adapter.FilesToolCall("patch", p.Files), len(p.Files) > 0
	}
	tc := adapter.NewToolCall(p.Tool, p.State.Input)
	var out string
	if json.Unmarshal(p.State.Output, &out) == nil {
		tc.Output = adapter.ClipOutput(out)
	}
	p.State.Metadata.apply(&tc)
	tc.Failed = tc.Failed || p.State.Status == "error"
	var reason string
	if json.Unmarshal(p.State.Error, &reason) == nil {
		tc.Error = adapter.ClipOutput(reason)
	}
	return tc, p.Tool != ""
}

// partTextRich is partText without the whitespace flattening: parts keep
// their own formatting, joined as paragraphs.
func (a *Adapter) partTextRich(dataDir, messageID string) string {
	text, _ := a.partsRich(dataDir, messageID)
	return text
}

// partsRich is the message's text and its tool calls, in part order.
func (a *Adapter) partsRich(dataDir, messageID string) (string, []adapter.ToolCall) {
	partDir := filepath.Join(dataDir, "storage", "part", messageID)
	entries, err := os.ReadDir(partDir)
	if err != nil {
		return "", nil
	}
	var out []string
	var tools []adapter.ToolCall
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(partDir, e.Name()))
		if err != nil {
			continue
		}
		var p partFile
		if json.Unmarshal(data, &p) != nil {
			continue
		}
		if p.Type == "text" {
			if t := strings.TrimSpace(p.Text); t != "" {
				out = append(out, t)
			}
		} else if tc, ok := toolCall(data, p.Type); ok {
			tools = append(tools, tc)
		}
	}
	return strings.Join(out, "\n\n"), tools
}

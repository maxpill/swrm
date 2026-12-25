// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

type messageFile struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	// Assistant messages carry modelID at the top level; user messages nest it.
	ModelID string `json:"modelID"`
	Model   struct {
		ProviderID string `json:"providerID"`
		ModelID    string `json:"modelID"`
	} `json:"model"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
}

// modelID is the model this message was answered by, blank when unrecorded.
func (m messageFile) modelID() string {
	if m.ModelID != "" {
		return m.ModelID
	}
	return m.Model.ModelID
}

type partFile struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// preview assembles the first turns from message + part files — bounded to
// maxTurns messages and a handful of parts each.
func (a *Adapter) preview(dataDir, sessionID string, maxTurns int) (string, error) {
	if dataDir == "" {
		dataDir = a.DataDir
	}
	msgDir := filepath.Join(dataDir, "storage", "message", sessionID)
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		return "", err
	}
	var msgs []messageFile
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(msgDir, e.Name()))
		if err != nil {
			continue
		}
		var m messageFile
		if json.Unmarshal(data, &m) == nil && m.ID != "" {
			msgs = append(msgs, m)
		}
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].Time.Created < msgs[j].Time.Created })
	if len(msgs) > maxTurns {
		msgs = msgs[:maxTurns]
	}

	var b strings.Builder
	for _, m := range msgs {
		text := a.partText(dataDir, m.ID)
		if text == "" {
			continue
		}
		label := "You"
		if m.Role == "assistant" {
			label = "OpenCode"
			if m.modelID() != "" {
				label = m.modelID()
			}
		}
		fmt.Fprintf(&b, "▸ %s\n%s\n\n", label, adapter.Truncate(text, 300))
	}
	return b.String(), nil
}

func (a *Adapter) partText(dataDir, messageID string) string {
	partDir := filepath.Join(dataDir, "storage", "part", messageID)
	entries, err := os.ReadDir(partDir)
	if err != nil {
		return ""
	}
	var out []string
	for i, e := range entries {
		if i > 20 {
			break
		}
		data, err := os.ReadFile(filepath.Join(partDir, e.Name()))
		if err != nil {
			continue
		}
		var p partFile
		if json.Unmarshal(data, &p) == nil && p.Type == "text" && p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(strings.Fields(strings.Join(out, " ")), " ")
}

// messageMetaAt counts a session's messages and finds the model that answered
// most recently.
//
// The count is one ReadDir. For the model, the newest message by its recorded
// creation time is used over a bounded window rather than trusting filename
// order: the ids look monotonic but that is nowhere documented, and sorting on
// an undocumented property is how a scanner starts reporting the wrong model
// after an upstream id change.
func (a *Adapter) messageMetaAt(dataDir, sessionID string) (count int, model string) {
	dir := filepath.Join(dataDir, "storage", "message", sessionID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, ""
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	count = len(names)
	sort.Strings(names)

	const window = 8
	if len(names) > window {
		names = names[len(names)-window:]
	}
	var newest int64
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var m messageFile
		if json.Unmarshal(data, &m) != nil || m.Role != "assistant" {
			continue
		}
		if id := m.modelID(); id != "" && m.Time.Created >= newest {
			newest, model = m.Time.Created, id
		}
	}
	return count, model
}

// firstPromptAt names an untitled legacy session after the first real prompt
// among its earliest user messages, "" when there is none.
func (a *Adapter) firstPromptAt(dataDir, sessionID string) string {
	dir := filepath.Join(dataDir, "storage", "message", sessionID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var users []messageFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m messageFile
		if json.Unmarshal(data, &m) == nil && m.ID != "" && m.Role == "user" {
			users = append(users, m)
		}
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Time.Created < users[j].Time.Created })
	for _, m := range users[:min(len(users), 5)] {
		if title := adapter.PickTitle([]string{a.partTextRich(dataDir, m.ID)}); title != "(empty)" {
			return title
		}
	}
	return ""
}

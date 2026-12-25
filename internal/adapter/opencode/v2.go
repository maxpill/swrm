// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// OpenCode 2 moved export/import under `session`, scoped export to the
// session's project (the cwd), dropped the root --fork, talks to a shared
// background server unless --standalone, and keeps sessions in session_v2 and
// session_message with a flat export document. Verified against 2.5.1.

var majors sync.Map // binary path + fingerprint → major version

// major is the installed opencode's major version: from hint (a detected
// version string) when it names one, else from `bin --version`, cached per
// binary build.
func major(ctx context.Context, bin, hint string) (int, error) {
	if m := majorVersion(hint); m > 0 {
		return m, nil
	}
	key := bin
	if st, err := os.Stat(bin); err == nil {
		key += "\x00" + adapter.FileFingerprint(st)
	}
	if m, ok := majors.Load(key); ok {
		return m.(int), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := adapter.VersionOutput(ctx, bin)
	if err != nil {
		return 0, fmt.Errorf("opencode --version: %w", err)
	}
	m := majorVersion(string(out))
	if m == 0 {
		return 0, fmt.Errorf("opencode --version printed no version: %q", strings.TrimSpace(string(out)))
	}
	majors.Store(key, m)
	return m, nil
}

// majorVersion reads "2.5.1", "v2.5.1" or "opencode v2.5.1"; 0 when none.
func majorVersion(s string) int {
	n, _ := strconv.Atoi(strings.SplitN(adapter.VersionToken(s), ".", 2)[0])
	return n
}

func exportArgs(v2 bool, id string) []string {
	if v2 {
		return []string{"session", "export", "--standalone", id}
	}
	return []string{"export", id}
}

func importArgs(v2 bool, file, dir string) []string {
	if !v2 {
		return []string{"import", file}
	}
	args := []string{"session", "import", "--standalone"}
	if dir != "" {
		args = append(args, "--directory", dir)
	}
	return append(args, file)
}

func deleteArgs(v2 bool, id string) []string {
	if v2 {
		return []string{"session", "delete", "--standalone", id}
	}
	return []string{"session", "delete", id}
}

var zeroTokens = map[string]any{"input": 0, "output": 0, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}}

// seedDocumentV2 is seedDocument in the 2.x export shape. Every key here is one
// import's schema rejects when missing.
func seedDocumentV2(r adapter.SeedRequest) map[string]any {
	now := r.Now
	if now.IsZero() {
		now = time.Now()
	}
	ms := now.UnixMilli()
	messages := make([]map[string]any, 0, len(r.Turns))
	for i, t := range r.Turns {
		created := ms + int64(i)
		m := map[string]any{"id": newID("msg", false)}
		if t.User {
			m["type"], m["text"] = "user", t.Text
			m["time"] = map[string]any{"created": created}
		} else {
			m["type"] = "assistant"
			m["time"] = map[string]any{"created": created, "completed": created}
			m["agent"] = "build"
			m["model"] = map[string]any{"id": "handoff", "providerID": "swrm"}
			m["content"] = []any{map[string]any{"type": "text", "text": t.Text}}
			m["finish"], m["cost"], m["tokens"] = "stop", 0, zeroTokens
		}
		messages = append(messages, m)
	}
	return map[string]any{
		"info": map[string]any{
			"id": newID("ses", true), "projectID": "global", "title": r.Title,
			"time":     map[string]any{"created": ms, "updated": ms + int64(len(r.Turns))},
			"location": map[string]any{"directory": r.Cwd},
			"cost":     0, "tokens": zeroTokens,
		},
		"messages": messages,
	}
}

// truncateExportV2 keeps the messages up to and including the anchored one,
// in creation order; kept is 0 when no message has that id.
func truncateExportV2(doc []byte, anchor string) ([]byte, int, error) {
	root, messages, err := splitExportV2(doc)
	if err != nil {
		return nil, 0, err
	}
	created := func(m map[string]any) float64 {
		t, _ := m["time"].(map[string]any)
		n, _ := t["created"].(json.Number)
		f, _ := n.Float64()
		return f
	}
	sort.SliceStable(messages, func(i, j int) bool { return created(messages[i]) < created(messages[j]) })
	for i, m := range messages {
		if m["id"] == anchor {
			root["messages"] = messages[:i+1]
			out, err := json.Marshal(root)
			return out, i + 1, err
		}
	}
	return nil, 0, nil
}

// remintExportV2 gives the session and every message a fresh id; 2.x messages
// carry no session id and parts live inside their message.
func remintExportV2(doc []byte) ([]byte, error) {
	root, messages, err := splitExportV2(doc)
	if err != nil {
		return nil, err
	}
	info, ok := root["info"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("export has no session info")
	}
	info["id"] = newID("ses", true)
	for _, m := range messages {
		m["id"] = newID("msg", false)
	}
	root["messages"] = messages
	return json.Marshal(root)
}

func splitExportV2(doc []byte) (map[string]any, []map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, nil, err
	}
	raw, ok := root["messages"].([]any)
	if !ok {
		return nil, nil, fmt.Errorf("export has no messages")
	}
	messages := make([]map[string]any, 0, len(raw))
	for _, m := range raw {
		mm, ok := m.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("export message is not an object")
		}
		messages = append(messages, mm)
	}
	return root, messages, nil
}

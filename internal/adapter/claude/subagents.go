// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// SubagentFiles implements adapter.SubagentEditor: every transcript under
// <id>/subagents/, workflow agents included.
func (a *Adapter) SubagentFiles(s adapter.Session) []string {
	var out []string
	dir := filepath.Join(strings.TrimSuffix(s.SourcePath, ".jsonl"), "subagents")
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "agent-") && strings.HasSuffix(p, ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// SubagentEdits implements adapter.SubagentEditor.
func (a *Adapter) SubagentEdits(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	var out []adapter.Message
	for _, f := range a.SubagentFiles(s) {
		from := len(out)
		var ids []string
		outcomes := map[string]toolOutcome{}
		err := adapter.EachLine(ctx, f, func(_ int, raw []byte) {
			var l line
			if !bytes.Contains(raw, toolUseMarker) && !bytes.Contains(raw, toolResultMarker) || json.Unmarshal(raw, &l) != nil {
				return
			}
			l.IsSidechain = false // every record of a sub-agent's file is one
			l.results(raw, outcomes)
			tools, toolIDs := l.tools(raw)
			if len(tools) == 0 {
				return
			}
			at, _ := time.Parse(time.RFC3339, l.Timestamp)
			ids = append(ids, toolIDs...)
			out = append(out, adapter.Message{Speaker: "Claude", At: at, Tools: tools})
		})
		if err != nil {
			return nil, err
		}
		attachOutcomes(out[from:], ids, outcomes)
	}
	return out, nil
}

var _ adapter.SubagentEditor = (*Adapter)(nil)

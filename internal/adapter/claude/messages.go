// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Messages returns the conversation as ordered, speaker-attributed turns.
// Unlike Transcript it preserves each message's own formatting — an exported
// code block should still be a code block.
func (a *Adapter) Messages(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	var fold adapter.ToolFolder
	var br branches
	seen := map[string]bool{}
	var toolIDs []string
	outcomes := map[string]toolOutcome{}
	err := adapter.EachLine(ctx, s.SourcePath, func(lineNo int, raw []byte) {
		raw = bytes.TrimSpace(raw)
		if !bytes.HasPrefix(raw, objectStart) {
			return
		}
		var l line
		if json.Unmarshal(raw, &l) != nil {
			return
		}
		l.results(raw, outcomes)
		speaker, text, ok := l.turn()
		br.add(&l, raw, text)
		tools, ids := l.tools(raw)
		toolIDs = append(toolIDs, ids...)
		if !ok {
			fold.Add(tools...)
			return
		}
		anchor := anchorOf(l.UUID, lineNo)
		if seen[anchor] {
			anchor = fmt.Sprintf("line:%d", lineNo)
		}
		seen[anchor] = true
		at, _ := time.Parse(time.RFC3339, l.Timestamp)
		fold.Push(adapter.Message{
			Speaker: speaker,
			Text:    text,
			At:      at,
			// The record's own uuid, which is what parentUuid chains reference.
			// Very old transcripts predate it, so fall back to the line number
			// rather than handing back an empty anchor.
			Anchor: anchor,
		}, tools...)
	})
	msgs := fold.Messages()
	attachOutcomes(msgs, toolIDs, outcomes)
	dead := br.abandoned()
	kept, k := msgs[:0], -1
	for _, m := range msgs {
		if m.Speaker == "You" {
			if k++; dead[k] && len(m.Tools) == 0 {
				continue
			}
		}
		kept = append(kept, m)
	}
	return kept, err
}

// attachOutcomes gives each call its result. The folder keeps tool calls in the
// order they were added, so the k-th call across all turns has the k-th id.
func attachOutcomes(msgs []adapter.Message, ids []string, outcomes map[string]toolOutcome) {
	k := 0
	for i := range msgs {
		for j := range msgs[i].Tools {
			if k < len(ids) {
				o, c := outcomes[ids[k]], &msgs[i].Tools[j]
				c.Output, c.Failed = o.text, o.failed
				for q := range c.Questions {
					c.Questions[q].Answer = strings.TrimSpace(o.answers[c.Questions[q].Text])
				}
			}
			k++
		}
	}
}

// anchorOf prefers the record's uuid and falls back to its line position.
// An anchor only has to be stable and unique within one transcript.
func anchorOf(uuid string, lineNo int) string {
	if uuid != "" {
		return uuid
	}
	return fmt.Sprintf("line:%d", lineNo)
}

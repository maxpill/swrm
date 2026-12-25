// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// Transcript returns the whole conversation as plain text for the search
// index. Unlike Preview it does not truncate turns — a search that only
// covered the first 300 characters of each message would miss most of the
// corpus — and it skips tool payloads, which are bulk without much signal.
func (a *Adapter) Transcript(ctx context.Context, s adapter.Session) (string, error) {
	var turns []string
	var prompts []int // which turns are prompts
	var br branches
	err := adapter.EachLine(ctx, s.SourcePath, func(_ int, raw []byte) {
		raw = bytes.TrimSpace(raw)
		if !bytes.HasPrefix(raw, objectStart) {
			return
		}
		var l line
		if json.Unmarshal(raw, &l) != nil {
			return
		}
		speaker, text, ok := l.turn()
		br.add(&l, raw, text)
		if !ok {
			return
		}
		if speaker == "You" {
			prompts = append(prompts, len(turns))
		}
		turns = append(turns, strings.Join(strings.Fields(text), " ")+"\n")
	})
	for k, dead := range br.abandoned() {
		if dead {
			turns[prompts[k]] = ""
		}
	}
	return strings.Join(turns, ""), err
}

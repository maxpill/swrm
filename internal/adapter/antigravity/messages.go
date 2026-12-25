// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"

	"github.com/maxpill/swrm/internal/adapter"
)

// Messages returns the conversation as ordered, speaker-attributed turns.
// readSteps already resolves the speaker per step; steps of unknown kinds
// are dropped there rather than guessed at. Tool steps are folded onto the
// turns around them, never turns of their own.
func (a *Adapter) Messages(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	steps, err := readSteps(ctx, s.SourcePath, 0)
	if err != nil {
		return nil, err
	}
	var fold adapter.ToolFolder
	for _, st := range steps {
		if st.Note != "" {
			fold.Note(st.Note)
			continue
		}
		if st.Tool != nil {
			fold.Add(*st.Tool)
			continue
		}
		fold.Push(adapter.Message{Speaker: st.Speaker, Text: st.Text, Anchor: st.Anchor, At: st.At})
	}
	return fold.Messages(), nil
}

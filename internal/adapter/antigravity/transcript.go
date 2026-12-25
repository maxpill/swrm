// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// Transcript returns the conversation's prose for the search index. Speaker
// attribution comes from stepSpeaker, which is read off real conversations
// rather than a schema swrm owns — but the index ranks words, not speakers,
// so a step whose kind is unrecognised costs a missing line and nothing else.
func (a *Adapter) Transcript(ctx context.Context, s adapter.Session) (string, error) {
	steps, err := readSteps(ctx, s.SourcePath, 0)
	if err != nil {
		return "", err
	}
	if len(steps) == 0 {
		return "", nil
	}
	var b strings.Builder
	for _, st := range steps {
		if st.Tool != nil || st.Note != "" {
			continue
		}
		b.WriteString(st.Text)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

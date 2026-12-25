// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// Transcript returns the whole rollout as plain text for the search index.
func (a *Adapter) Transcript(ctx context.Context, s adapter.Session) (string, error) {
	msgs, err := sessionMessages(ctx, s, false)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Text)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// Transcript concatenates a session's message text for the search index.
// Text lives in separate part files, not on the message JSON, so it is read through Messages.
func (a *Adapter) Transcript(ctx context.Context, s adapter.Session) (string, error) {
	msgs, err := a.Messages(ctx, s)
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

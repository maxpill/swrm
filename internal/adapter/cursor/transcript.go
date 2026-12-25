// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package cursor

import (
	"context"

	"github.com/maxpill/swrm/internal/adapter"
)

// Transcript is unsupported: Cursor's chats live server-side, so there is no local text to index.
func (a *Adapter) Transcript(context.Context, adapter.Session) (string, error) {
	return "", adapter.ErrNotSupported
}

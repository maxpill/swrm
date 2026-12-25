// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package cursor

import (
	"context"

	"github.com/maxpill/swrm/internal/adapter"
)

// Messages is unsupported: cursor-agent keeps chats server-side.
func (a *Adapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}

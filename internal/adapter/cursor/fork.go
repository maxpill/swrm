// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package cursor

import (
	"context"

	"github.com/maxpill/swrm/internal/adapter"
)

// Cursor keeps its chats server-side, so there is nothing local to fork, forget
// or move. See the package comment for what is and is not supported.
func (a *Adapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}

func (a *Adapter) Delete(context.Context, adapter.Session) error {
	return adapter.ErrNotSupported
}

func (a *Adapter) SessionFiles(adapter.Session) []string { return nil }

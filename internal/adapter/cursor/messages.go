package cursor

import (
	"context"

	"github.com/maxpill/swrm/internal/adapter"
)

// Messages is unsupported: cursor-agent keeps chats server-side.
func (a *Adapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}

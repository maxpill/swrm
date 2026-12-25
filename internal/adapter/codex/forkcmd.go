// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"fmt"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// ForkCommand continues a session through `codex fork`. A profile's session
// is refused: nothing here establishes that the fork lands in the profile's home.
func (a *Adapter) ForkCommand(s adapter.Session) (process.Spec, error) {
	if _, ok := historyDB(s); ok {
		return process.Spec{}, errNoRollout
	}
	if s.Account != "" {
		return process.Spec{}, fmt.Errorf("codex fork of a profile session: %w", adapter.ErrNotSupported)
	}
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"fork", s.ID}, Dir: s.Cwd}, nil
}

// HeadlessCommand runs one prompt read from stdin.
func (a *Adapter) HeadlessCommand(cwd string) (process.Spec, error) {
	bin, _ := a.binary()
	return process.Spec{Cmd: bin, Args: []string{"exec", "--ephemeral", "--skip-git-repo-check", "-"}, Dir: cwd}, nil
}

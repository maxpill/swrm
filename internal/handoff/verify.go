// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"fmt"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// verifySeed is the drift check run on every written session before launch.
// The target's own reader must read back exactly the turns written — anything
// a format change made unreadable to swrm shows up here — and the records must
// not hold a key the CLI's newest self-written file no longer has, which is
// what a renamed or dropped field looks like from outside.
func verifySeed(ctx context.Context, a adapter.Adapter, s adapter.Session, turns []adapter.SeedTurn, env []string) error {
	msgs, err := a.Messages(ctx, s)
	if err != nil {
		return fmt.Errorf("reading it back: %w", err)
	}
	if len(msgs) != len(turns) {
		return fmt.Errorf("it reads back as %d turns, not %d", len(msgs), len(turns))
	}
	for i, m := range msgs {
		if (m.Speaker == userSpeaker) != turns[i].User || strings.TrimSpace(m.Text) != strings.TrimSpace(turns[i].Text) {
			return fmt.Errorf("turn %d reads back differently", i+1)
		}
	}
	p, ok := a.(adapter.ShapeProber)
	if !ok {
		return nil
	}
	ref, ok := p.ReferenceSession(env, s.SourcePath)
	if !ok {
		return nil
	}
	ours, err := p.ShapeOf(s.SourcePath)
	if err != nil {
		return err
	}
	vendor, err := p.ShapeOf(ref)
	if err != nil {
		return nil // an unreadable reference proves nothing either way
	}
	if drift := adapter.ShapeDrift(ours, vendor); len(drift) > 0 {
		return fmt.Errorf("the CLI's own sessions no longer carry %s", strings.Join(drift, ", "))
	}
	return nil
}

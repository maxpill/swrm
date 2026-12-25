// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/session"
)

type sourcesAdapter struct {
	fakeResumeAdapter
	got adapter.SourceState
}

func (*sourcesAdapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{LocalSessionEnumeration: true}
}

func (a *sourcesAdapter) ListSessions(_ context.Context, o adapter.ListOpts) ([]adapter.Session, error) {
	a.got, _ = o.Sources.Get("/big")
	o.Sources.Put("/big", adapter.SourceState{Off: 2})
	return nil, nil
}

// A scan resumes from the source states the cache holds.
func TestTheListScanResumesFromTheCachedStates(t *testing.T) {
	hermeticHome(t)
	before := adapter.All()
	a := &sourcesAdapter{}
	adapter.Reset([]adapter.Adapter{a})
	t.Cleanup(func() { adapter.Reset(before) })

	s := newSessionsScreen(NewTheme())
	s.cache = &session.Cache{Sources: map[string]adapter.SourceState{"/big": {CLI: a.Info().ID, Off: 1}}}
	msg := s.scanCmd()()
	if batch, ok := msg.(tea.BatchMsg); ok {
		msg = batch[0]()
	}
	s.Update(msg)
	if a.got.Off != 1 {
		t.Errorf("the scan was given %+v, want the cached state", a.got)
	}
	if got := s.cache.Sources["/big"].Off; got != 2 {
		t.Errorf("cached offset = %d after the scan, want the new one", got)
	}
}

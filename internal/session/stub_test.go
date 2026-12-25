// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package session

import (
	"context"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

type stubAdapter struct {
	id        string
	sessions  []adapter.Session
	supported bool
}

func (s stubAdapter) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: s.id} }
func (s stubAdapter) Detect(_ context.Context) (adapter.Detection, error) {
	return adapter.Detection{}, nil
}
func (s stubAdapter) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{LocalSessionEnumeration: s.supported}
}
func (s stubAdapter) ListSessions(_ context.Context, opts adapter.ListOpts) ([]adapter.Session, error) {
	out := make([]adapter.Session, len(s.sessions))
	copy(out, s.sessions)
	return out, nil
}
func (s stubAdapter) Preview(_ context.Context, _ adapter.Session, _ int) (string, error) {
	return "", nil
}
func (s stubAdapter) Transcript(_ context.Context, _ adapter.Session) (string, error) {
	return "", nil
}
func (s stubAdapter) Messages(_ context.Context, _ adapter.Session) ([]adapter.Message, error) {
	return nil, nil
}
func (s stubAdapter) ResumeCommand(_ adapter.Session) (process.Spec, error) {
	return process.Spec{}, nil
}
func (s stubAdapter) ResumeLatestCommand(_ string) (process.Spec, error) {
	return process.Spec{}, nil
}
func (s stubAdapter) LaunchCommand(_ string, _ []string) (process.Spec, error) {
	return process.Spec{}, nil
}
func (s stubAdapter) InitialPromptArgs(_ string) ([]string, error) { return nil, nil }
func (s stubAdapter) Fork(_ context.Context, _ adapter.Session, _ string) (adapter.Session, error) {
	return adapter.Session{}, nil
}
func (s stubAdapter) Delete(_ context.Context, _ adapter.Session) error { return nil }
func (s stubAdapter) SessionFiles(_ adapter.Session) []string           { return nil }
func (s stubAdapter) ConfigTargets() adapter.ConfigTargets              { return adapter.ConfigTargets{} }
func (s stubAdapter) Descriptor() adapter.Descriptor                    { return adapter.Descriptor{} }

// panicAdapter's ListSessions panics, as a parser bug would.
type panicAdapter struct{ stubAdapter }

func (panicAdapter) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	panic("parser bug")
}

// sourceAdapter records the states its scan was given and puts one per path.
type sourceAdapter struct {
	stubAdapter
	got  map[string]adapter.SourceState
	put  map[string]adapter.SourceState
	fail error
}

func (s *sourceAdapter) ListSessions(_ context.Context, opts adapter.ListOpts) ([]adapter.Session, error) {
	s.got = map[string]adapter.SourceState{}
	for p := range s.put {
		if st, ok := opts.Sources.Get(p); ok {
			s.got[p] = st
		}
		opts.Sources.Put(p, s.put[p])
	}
	return s.sessions, s.fail
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"sort"
)

// Registry holds an immutable, ordered set of adapters.
//
// Constructed once in the composition boundary (cmd/swrm/main.go) and
// passed explicitly to every operation that needs adapter metadata. New code
// takes a Registry value; registry.go still keeps a package-level list.
type Registry struct {
	ordered []Adapter
	byID    map[string]Adapter
}

// NewRegistry validates and freezes a list of adapters. Construction
// fails on empty IDs, duplicate IDs, or an empty list — these are all
// programmer errors and would otherwise surface as silent fallthroughs
// later.
func NewRegistry(adapters ...Adapter) (Registry, error) {
	if len(adapters) == 0 {
		return Registry{}, errEmptyRegistry
	}
	r := Registry{
		ordered: make([]Adapter, len(adapters)),
		byID:    make(map[string]Adapter, len(adapters)),
	}
	for i, a := range adapters {
		id := a.Info().ID
		if id == "" {
			return Registry{}, &registryErr{idx: i, msg: "empty adapter ID"}
		}
		if _, dup := r.byID[id]; dup {
			return Registry{}, &registryErr{msg: "duplicate adapter ID " + id}
		}
		r.ordered[i] = a
		r.byID[id] = a
	}
	return r, nil
}

// MustNewRegistry panics on construction failure. Use at composition
// boundaries (main.go, TestMain) where a bad list is a programmer error.
func MustNewRegistry(adapters ...Adapter) Registry {
	r, err := NewRegistry(adapters...)
	if err != nil {
		panic("adapter.MustNewRegistry: " + err.Error())
	}
	return r
}

type registryErr struct {
	idx int
	msg string
}

func (e *registryErr) Error() string {
	if e.idx > 0 {
		return e.msg
	}
	return e.msg
}

var errEmptyRegistry = &registryErr{msg: "adapter registry must have at least one adapter"}

// All returns the adapters in registration order. Callers must not mutate
// the returned slice.
func (r Registry) All() []Adapter {
	return r.ordered
}

// ByID looks up an adapter by ID. The bool reports membership so callers
// can produce their own error message with context.
func (r Registry) ByID(id string) (Adapter, bool) {
	a, ok := r.byID[id]
	return a, ok
}

// IDs returns every registered adapter's ID in registration order.
func (r Registry) IDs() []string {
	out := make([]string, len(r.ordered))
	for i, a := range r.ordered {
		out[i] = a.Info().ID
	}
	return out
}

// SortedIDs returns IDs lexicographically — handy for stable test
// assertions.
func (r Registry) SortedIDs() []string {
	out := r.IDs()
	sort.Strings(out)
	return out
}

// DetectAll runs Detect concurrently, reusing the on-disk detect cache.
// Equivalent to the package-level DetectAll but takes the registry
// explicitly so there is no hidden global dependency.
func (r Registry) DetectAll(ctx context.Context) map[string]Detection {
	return DetectAll(ctx, r.ordered)
}

// Installed returns every adapter whose CLI is actually present, in
// registry order. The shape most callers want.
func (r Registry) Installed(ctx context.Context) []Installed {
	all := r.ordered
	dets := r.DetectAll(ctx)
	out := make([]Installed, 0, len(all))
	for _, a := range all {
		if det, ok := dets[a.Info().ID]; ok && det.Installed {
			out = append(out, Installed{Adapter: a, Detection: det})
		}
	}
	return out
}

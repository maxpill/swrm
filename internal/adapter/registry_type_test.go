// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"sort"
	"testing"

	"github.com/maxpill/swrm/internal/process"
)

type fakeAdapter struct{ id string }

func (f fakeAdapter) Info() CLIInfo { return CLIInfo{ID: f.id} }
func (f fakeAdapter) Detect(_ context.Context) (Detection, error) {
	return Detection{}, nil
}
func (f fakeAdapter) Capabilities() Capabilities { return Capabilities{} }
func (f fakeAdapter) ListSessions(_ context.Context, _ ListOpts) ([]Session, error) {
	return nil, nil
}
func (f fakeAdapter) Preview(_ context.Context, _ Session, _ int) (string, error) {
	return "", nil
}
func (f fakeAdapter) Transcript(_ context.Context, _ Session) (string, error) {
	return "", nil
}
func (f fakeAdapter) Messages(_ context.Context, _ Session) ([]Message, error) {
	return nil, nil
}
func (f fakeAdapter) ResumeCommand(_ Session) (process.Spec, error) {
	return process.Spec{}, nil
}
func (f fakeAdapter) ResumeLatestCommand(_ string) (process.Spec, error) {
	return process.Spec{}, nil
}
func (f fakeAdapter) LaunchCommand(_ string, _ []string) (process.Spec, error) {
	return process.Spec{}, nil
}
func (f fakeAdapter) InitialPromptArgs(_ string) ([]string, error) { return nil, nil }
func (f fakeAdapter) Fork(_ context.Context, _ Session, _ string) (Session, error) {
	return Session{}, nil
}
func (f fakeAdapter) Delete(_ context.Context, _ Session) error { return nil }
func (f fakeAdapter) SessionFiles(_ Session) []string           { return nil }
func (f fakeAdapter) ConfigTargets() ConfigTargets              { return ConfigTargets{} }
func (f fakeAdapter) Descriptor() Descriptor                    { return Descriptor{} }

func TestRegistryRejectsEmpty(t *testing.T) {
	if _, err := NewRegistry(); err == nil {
		t.Fatal("expected error for empty registry")
	}
}

func TestRegistryRejectsDuplicate(t *testing.T) {
	if _, err := NewRegistry(fakeAdapter{id: "a"}, fakeAdapter{id: "a"}); err == nil {
		t.Fatal("expected error for duplicate ID")
	}
}

func TestRegistryRejectsEmptyID(t *testing.T) {
	if _, err := NewRegistry(fakeAdapter{id: ""}); err == nil {
		t.Fatal("expected error for empty ID")
	}
}

func TestRegistryPreservesOrderAndLookup(t *testing.T) {
	a, b, c := fakeAdapter{id: "alpha"}, fakeAdapter{id: "beta"}, fakeAdapter{id: "gamma"}
	r, err := NewRegistry(a, b, c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	all := r.All()
	if len(all) != 3 || all[0].Info().ID != "alpha" || all[2].Info().ID != "gamma" {
		t.Fatalf("order not preserved: %+v", all)
	}
	if got, ok := r.ByID("beta"); !ok || got != b {
		t.Fatalf("lookup failed: %+v %v", got, ok)
	}
	if _, ok := r.ByID("missing"); ok {
		t.Fatal("missing key should not resolve")
	}
	ids := r.SortedIDs()
	want := []string{"alpha", "beta", "gamma"}
	sort.Strings(want)
	for i, v := range want {
		if ids[i] != v {
			t.Fatalf("sorted mismatch at %d: %s != %s", i, ids[i], v)
		}
	}
}

// TestRegistryAcceptsRealAdapters guards against duplicate IDs in the adapter set.
// It uses fake adapters with the real IDs, since the adapter root can't import concrete adapters.
func TestRegistryAcceptsRealAdapters(t *testing.T) {
	_, err := NewRegistry(fakeAdapter{id: "claude"}, fakeAdapter{id: "codex"})
	if err != nil {
		t.Fatalf("real-shaped adapter set rejected: %v", err)
	}
}

// TestRegistryInstalledShape confirms the public shape exposes both the
// adapter and the detection for downstream call sites that only know
// about the registry type. The fake adapter returns an empty Detection,
// which is what `Installed` filters out — so the registry call should
// return zero entries. The registry method itself still type-checks.
func TestRegistryInstalledShape(t *testing.T) {
	r, err := NewRegistry(fakeAdapter{id: "alpha"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := r.Installed(context.Background())
	if len(got) != 0 {
		t.Fatalf("installed shape mismatch (fake is not installed): %+v", got)
	}
}

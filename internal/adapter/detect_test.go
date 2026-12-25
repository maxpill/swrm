// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/process"
)

// fakeCLI is a minimal Adapter whose Detect counts invocations and reports a
// version that changes every call — so a cache hit is unmistakable.
type fakeCLI struct {
	id         string
	binaryPath string // "" → not installed
	calls      atomic.Int64
}

func (f *fakeCLI) Info() CLIInfo {
	return CLIInfo{ID: f.id, DisplayName: f.id, Binary: f.id}
}

func (f *fakeCLI) Detect(context.Context) (Detection, error) {
	n := f.calls.Add(1)
	if f.binaryPath == "" {
		return Detection{Installed: false}, nil
	}
	return Detection{
		Installed:  true,
		BinaryPath: f.binaryPath,
		Version:    fmt.Sprintf("v%d", n),
	}, nil
}

func (f *fakeCLI) Capabilities() Capabilities { return Capabilities{} }
func (f *fakeCLI) ListSessions(context.Context, ListOpts) ([]Session, error) {
	return nil, ErrNotSupported
}
func (f *fakeCLI) Preview(context.Context, Session, int) (string, error) { return "", nil }
func (f *fakeCLI) Messages(context.Context, Session) ([]Message, error) {
	return nil, ErrNotSupported
}
func (f *fakeCLI) InitialPromptArgs(string) ([]string, error) {
	return nil, ErrNotSupported
}
func (f *fakeCLI) Transcript(context.Context, Session) (string, error) {
	return "", ErrNotSupported
}
func (f *fakeCLI) ResumeCommand(Session) (process.Spec, error)          { return process.Spec{}, nil }
func (f *fakeCLI) ResumeLatestCommand(string) (process.Spec, error)     { return process.Spec{}, nil }
func (f *fakeCLI) LaunchCommand(string, []string) (process.Spec, error) { return process.Spec{}, nil }
func (f *fakeCLI) ConfigTargets() ConfigTargets                         { return ConfigTargets{} }
func (f *fakeCLI) Descriptor() Descriptor                               { return Descriptor{} }
func (f *fakeCLI) Fork(context.Context, Session, string) (Session, error) {
	return Session{}, ErrNotSupported
}
func (f *fakeCLI) Delete(context.Context, Session) error { return ErrNotSupported }
func (f *fakeCLI) SessionFiles(Session) []string         { return nil }

// isolatedCache points config.CacheDir at a temp dir for this test only.
func isolatedCache(t *testing.T) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("SWRM_NO_DETECT_CACHE", "")
}

func fakeBinary(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDetectAllCachesUnchangedBinary(t *testing.T) {
	isolatedCache(t)
	f := &fakeCLI{id: "fake", binaryPath: fakeBinary(t, "#!/bin/sh\n")}
	ctx := context.Background()

	first := DetectAll(ctx, []Adapter{f})
	if first["fake"].Version != "v1" {
		t.Fatalf("first detect = %q, want v1", first["fake"].Version)
	}

	second := DetectAll(ctx, []Adapter{f})
	if f.calls.Load() != 1 {
		t.Errorf("Detect ran %d times, want 1 — the cache did nothing", f.calls.Load())
	}
	if second["fake"].Version != "v1" {
		t.Errorf("cached version = %q, want v1", second["fake"].Version)
	}
}

func TestDetectAllInvalidatesWhenBinaryChanges(t *testing.T) {
	isolatedCache(t)
	bin := fakeBinary(t, "#!/bin/sh\n")
	f := &fakeCLI{id: "fake", binaryPath: bin}
	ctx := context.Background()

	DetectAll(ctx, []Adapter{f})

	// An upgrade in place: same path, different content.
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n# upgraded\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := DetectAll(ctx, []Adapter{f})
	if f.calls.Load() != 2 {
		t.Fatalf("Detect ran %d times, want 2 — a CLI upgrade served a stale version", f.calls.Load())
	}
	if got["fake"].Version != "v2" {
		t.Errorf("version = %q, want v2", got["fake"].Version)
	}
}

// A missing binary must never be cached: Detect is cheap in that case (no
// subprocess), and caching "absent" would hide a fresh install.
func TestDetectAllNeverCachesMissingCLI(t *testing.T) {
	isolatedCache(t)
	f := &fakeCLI{id: "ghost"}
	ctx := context.Background()

	DetectAll(ctx, []Adapter{f})
	got := DetectAll(ctx, []Adapter{f})

	if f.calls.Load() != 2 {
		t.Errorf("Detect ran %d times, want 2", f.calls.Load())
	}
	if got["ghost"].Installed {
		t.Error("ghost reported as installed")
	}
}

func TestDetectAllEnvEscapeHatchBypassesCache(t *testing.T) {
	isolatedCache(t)
	f := &fakeCLI{id: "fake", binaryPath: fakeBinary(t, "#!/bin/sh\n")}
	ctx := context.Background()

	DetectAll(ctx, []Adapter{f})
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	got := DetectAll(ctx, []Adapter{f})

	if f.calls.Load() != 2 {
		t.Errorf("Detect ran %d times with SWRM_NO_DETECT_CACHE set, want 2", f.calls.Load())
	}
	if got["fake"].Version != "v2" {
		t.Errorf("version = %q, want v2", got["fake"].Version)
	}
}

func TestInstalledAllFiltersAndPreservesOrder(t *testing.T) {
	isolatedCache(t)
	defer func(saved []Adapter) { registry = saved }(registry)
	registry = []Adapter{
		&fakeCLI{id: "one", binaryPath: fakeBinary(t, "1")},
		&fakeCLI{id: "ghost"},
		&fakeCLI{id: "two", binaryPath: fakeBinary(t, "2")},
	}

	got := InstalledAll(context.Background())
	if len(got) != 2 {
		t.Fatalf("got %d installed, want 2", len(got))
	}
	if got[0].Adapter.Info().ID != "one" || got[1].Adapter.Info().ID != "two" {
		t.Errorf("registry order lost: %s, %s", got[0].Adapter.Info().ID, got[1].Adapter.Info().ID)
	}
}

// A cache miss detects on a goroutine while later cache hits are filled in on
// the caller's; both write the same maps. Run under -race.
func TestDetectAllMixesHitsAndMissesWithoutRacing(t *testing.T) {
	isolatedCache(t)
	ctx := context.Background()
	var hits []Adapter
	for i := range 8 {
		hits = append(hits, &fakeCLI{id: fmt.Sprintf("hit%d", i), binaryPath: fakeBinary(t, "#!/bin/sh\n")})
	}
	DetectAll(ctx, hits)

	var mixed []Adapter
	for i, h := range hits {
		mixed = append(mixed, &fakeCLI{id: fmt.Sprintf("miss%d", i), binaryPath: fakeBinary(t, "#!/bin/sh\n")}, h)
	}
	got := DetectAll(ctx, mixed)
	if len(got) != len(mixed) {
		t.Errorf("detected %d of %d", len(got), len(mixed))
	}
}

// A --version that leaves a child holding stdout (a CLI starting a background
// server) must not keep VersionOutput waiting after the CLI exits.
func TestVersionOutputDoesNotWaitOnAChildHoldingStdout(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 30 &\necho 1.2.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	out, err := VersionOutput(context.Background(), bin)
	if err != nil || strings.TrimSpace(string(out)) != "1.2.3" {
		t.Fatalf("out %q err %v", out, err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %s", d)
	}
}

// A --version that fails says nothing about the binary, so its result must not be cached.
func TestDetectAllRetriesAFailedVersionCheck(t *testing.T) {
	isolatedCache(t)
	f := &fakeCLI{id: "fake", binaryPath: fakeBinary(t, "#!/bin/sh\n")}
	st, err := os.Stat(f.binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	failed := Detection{Installed: true, BinaryPath: f.binaryPath}
	if _, ok := newDetectEntry(failed); ok {
		t.Error("a detection without a version is cacheable")
	}
	saveDetectCache(&detectCache{Version: detectCacheVersion, Entries: map[string]detectEntry{
		"fake": {Fingerprint: FileFingerprint(st), CheckedAt: time.Now(), Detection: failed},
	}})
	if got := DetectAll(context.Background(), []Adapter{f}); got["fake"].Version != "v1" {
		t.Errorf("version = %q, want a fresh check", got["fake"].Version)
	}
}

type panicCLI struct{ fakeCLI }

func (*panicCLI) Detect(context.Context) (Detection, error) { panic("probe bug") }

func TestDetectAllRecoversDetectPanic(t *testing.T) {
	isolatedCache(t)
	ok := &fakeCLI{id: "fine", binaryPath: fakeBinary(t, "#!/bin/sh\n")}
	got := DetectAll(context.Background(), []Adapter{&panicCLI{fakeCLI{id: "bad"}}, ok})
	if _, found := got["bad"]; found {
		t.Errorf("panicking Detect produced a detection: %+v", got["bad"])
	}
	if got["fine"].Version != "v1" {
		t.Errorf("fine = %+v, want it detected", got["fine"])
	}
}

// A full cache hit has nothing to save.
func TestDetectAllCacheHitLeavesTheFileAlone(t *testing.T) {
	isolatedCache(t)
	f := &fakeCLI{id: "fake", binaryPath: fakeBinary(t, "#!/bin/sh\n")}
	DetectAll(context.Background(), []Adapter{f})
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(detectCachePath(), old, old); err != nil {
		t.Fatal(err)
	}
	DetectAll(context.Background(), []Adapter{f})
	st, err := os.Stat(detectCachePath())
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(old) {
		t.Errorf("detect.json rewritten on a full cache hit: mtime %v", st.ModTime())
	}
}

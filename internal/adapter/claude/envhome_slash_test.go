// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

// A profile home given with a trailing slash is still one home: its sessions are listed once.
func TestTrailingSlashConfigDirListsProfileOnce(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "claude", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p.Home)
	placeFixture(t, p.Home)
	t.Setenv("CLAUDE_CONFIG_DIR", p.Home+"/")
	sessions, err := New().ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions for a one-session profile: %+v", len(sessions), sessions)
	}
}

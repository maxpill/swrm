// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

//go:build manual

// Package manual holds a live round-trip against real CLI data. Run with:
//
//	go test -tags manual ./internal/trash/manual -run TestLive -v -args <session-id>
package manual

// A real trash round-trip against one of the throwaway probe sessions.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/trash"
)

func sum(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "ERR:" + err.Error()
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func TestLiveTrashRoundTrip(t *testing.T) {
	target := os.Args[len(os.Args)-1]
	a := codex.New()
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var s adapter.Session
	for _, x := range sessions {
		if x.ID == target {
			s = x
		}
	}
	if s.ID == "" {
		t.Skip("session not found — pass an id with -args")
	}
	before := sum(s.SourcePath)
	t.Logf("original: %s\n  sha=%s\n", s.SourcePath, before)

	e, err := trash.Move(s)
	if err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(s.SourcePath)
	t.Logf("after trash: gone from vendor dir = %v, %d bytes held\n", os.IsNotExist(statErr), e.Bytes)

	list, _ := trash.List()
	t.Logf("trash list: %d entries, first = %s\n", len(list), list[0].Key())

	if _, err := trash.Restore(e.CLI, e.SessionID); err != nil {
		t.Fatal(err)
	}
	after := sum(s.SourcePath)
	t.Logf("after restore: sha=%s  identical=%v\n", after, before == after)

	list, _ = trash.List()
	t.Logf("trash list after restore: %d entries\n", len(list))
}

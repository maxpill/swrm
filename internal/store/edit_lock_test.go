// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"testing"
	"time"
)

func TestEditMCPDefsWaitsForARunningSync(t *testing.T) {
	l := testLayout(t)
	unlock, err := l.lockSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- l.EditMCPDefs(context.Background(), func(d *MCPDefs) error {
			return d.Set("x", MCPDef{Command: "x"})
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("edit ran while a sync held the lock (err: %v)", err)
	case <-time.After(150 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if defs, _ := l.LoadMCPDefs(); defs.Servers["x"].Command != "x" {
		t.Fatalf("edit not saved: %v", defs.Servers)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLockSyncHonoursContext(t *testing.T) {
	l := testLayout(t)
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	unlock, err := l.lockSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := l.lockSync(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded while the lock is held", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("lockSync did not return promptly after cancellation")
	}

	unlock()
	again, err := l.lockSync(context.Background())
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	again()
}

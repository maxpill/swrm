// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

type slowDetectAdapter struct {
	fakeSyncAdapter
	started chan struct{}
}

func (s slowDetectAdapter) Detect(ctx context.Context) (adapter.Detection, error) {
	close(s.started)
	<-ctx.Done()
	return adapter.Detection{Installed: true}, nil
}

// A CLI whose version check hangs must not hold the sync lock: a store edit
// made meanwhile gets it at once.
func TestSyncDoesNotHoldTheLockWhileDetecting(t *testing.T) {
	f := newItemsFixture(t)
	started := make(chan struct{})
	reg := adapter.MustNewRegistry(slowDetectAdapter{
		fakeSyncAdapter: fakeSyncAdapter{id: "claude", installed: true}, started: started})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.l.Sync(ctx, SyncOptions{Registry: reg})
	}()
	<-started
	edit, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	if err := f.l.Locked(edit, func() error { return nil }); err != nil {
		t.Errorf("an edit waited on the sync's version checks: %v", err)
	}
	cancel()
	<-done
}

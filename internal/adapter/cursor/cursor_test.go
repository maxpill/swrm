// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package cursor

import (
	"context"
	"errors"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func TestConformance(t *testing.T) {
	installFake(t, isolate(t))
	conformance.Run(t, New())
}

func TestNoLocalEnumeration(t *testing.T) {
	a := New()
	if a.Capabilities().LocalSessionEnumeration {
		t.Fatal("cursor must not claim local enumeration")
	}
	_, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if !errors.Is(err, adapter.ErrNotSupported) {
		t.Errorf("want ErrNotSupported, got %v", err)
	}
}

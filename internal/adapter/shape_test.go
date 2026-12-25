// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"slices"
	"testing"
)

func TestShapeDriftIgnoresVendorAdditionsAndReportsRemovals(t *testing.T) {
	ours := Shape{"user": {"uuid", "parentUuid", "message"}, "custom-title": {"customTitle"}}
	vendor := Shape{"user": {"uuid", "parentId", "message", "newField"}}
	got := ShapeDrift(ours, vendor)
	if !slices.Equal(got, []string{"user.parentUuid"}) {
		t.Fatalf("drift = %v", got)
	}
	if got := ShapeDrift(ours, Shape{"user": {"uuid", "parentUuid", "message", "x"}}); len(got) != 0 {
		t.Fatalf("an added vendor key read as drift: %v", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"
	"testing"
)

func TestLogoRendersAllRows(t *testing.T) {
	logo := Logo()
	if strings.TrimSpace(logo) == "" {
		t.Fatal("Logo returned empty string")
	}
	lines := strings.Split(logo, "\n")
	if len(lines) != 4 {
		t.Fatalf("Logo returned %d lines, want 4", len(lines))
	}
}

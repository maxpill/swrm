// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import "testing"

func TestListWindowOffset(t *testing.T) {
	total := 50
	rows := 10

	// Starting at top
	start, end := listWindowOffset(0, total, rows, 0)
	if start != 0 || end != 10 {
		t.Fatalf("at 0: got [%d, %d], want [0, 10]", start, end)
	}

	// Moving down within window: window does not scroll until boundary
	for c := 1; c <= 7; c++ {
		start, _ = listWindowOffset(c, total, rows, start)
		if start != 0 {
			t.Fatalf("cursor %d: window scrolled early to %d", c, start)
		}
	}

	// At c=8: hits bottom pad (rows - pad = 8), window scrolls to 1
	start, end = listWindowOffset(8, total, rows, start)
	if start != 1 || end != 11 {
		t.Fatalf("cursor 8: got [%d, %d], want [1, 11]", start, end)
	}

	// Continue scrolling down to c=25
	for c := 9; c <= 25; c++ {
		start, _ = listWindowOffset(c, total, rows, start)
	}
	expectedStart := 25 - rows + 1 + 2 // 18
	if start != expectedStart {
		t.Fatalf("at 25: got start %d, want %d", start, expectedStart)
	}

	// Now move UP from c=25: window must NOT scroll immediately!
	// Cursor should move freely up between row 25 and row 18+2=20 without start changing
	for c := 24; c >= 20; c-- {
		start, _ = listWindowOffset(c, total, rows, start)
		if start != expectedStart {
			t.Fatalf("moving up at %d: start shifted to %d, want %d", c, start, expectedStart)
		}
	}

	// At c=19: hits top pad (18+2=20), window should scroll up by 1
	start, _ = listWindowOffset(19, total, rows, start)
	if start != 17 {
		t.Fatalf("cursor 19: got start %d, want 17", start)
	}

	// Jump to bottom: clamped at total - rows
	start, end = listWindowOffset(49, total, rows, start)
	if start != 40 || end != 50 {
		t.Fatalf("at end 49: got [%d, %d], want [40, 50]", start, end)
	}

	// Moving up from end: stays at 40 until cursor < 40 + pad
	for c := 48; c >= 42; c-- {
		start, _ = listWindowOffset(c, total, rows, start)
		if start != 40 {
			t.Fatalf("moving up from bottom at %d: got start %d, want 40", c, start)
		}
	}
}

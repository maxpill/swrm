// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import "testing"

func TestMoneyMarksEstimates(t *testing.T) {
	if got := money(85.07, true); got != "~$   85.07" {
		t.Errorf("estimate = %q", got)
	}
	if got := money(85.07, false); got != "$    85.07" {
		t.Errorf("exact = %q", got)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"strings"
	"testing"
)

func TestConfirmReadsConsecutiveLines(t *testing.T) {
	stdinReader = bufio.NewReader(strings.NewReader("y\nn\nyes\n"))
	t.Cleanup(func() { stdinReader = nil })
	for i, want := range []bool{true, false, true} {
		if got := confirm(""); got != want {
			t.Errorf("prompt %d = %v, want %v", i, got, want)
		}
	}
	if confirm("") {
		t.Error("EOF must answer no")
	}
}

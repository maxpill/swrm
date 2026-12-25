// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import "testing"

func TestUnderDirRoot(t *testing.T) {
	if !UnderDir("/a/b", "/") {
		t.Fatal("every absolute path is under /")
	}
	if UnderDir("/ab", "/a") {
		t.Fatal("/ab is not under /a")
	}
}

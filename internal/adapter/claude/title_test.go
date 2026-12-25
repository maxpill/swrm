// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"path/filepath"
	"testing"
)

func TestTitleSkipsAnImageOnlyAndANoiseFirstPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeTranscript(t, path,
		userLine("a", "<command-name>/model</command-name>"),
		userLine("b", "[Image #1]"),
		userLine("c", "why does the parser drop unicode"),
	)
	meta, err := scanLight(path)
	if err != nil || meta.title != "why does the parser drop unicode" {
		t.Fatalf("title = %q, err %v", meta.title, err)
	}
}

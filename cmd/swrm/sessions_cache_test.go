// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadCacheForWriteRefusesCorruptCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	if c, err := loadCacheForWrite(path); err != nil || c == nil {
		t.Errorf("missing cache: %v, %v", c, err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := loadCacheForWrite(path)
	if err != nil || c == nil {
		t.Fatalf("corrupt cache: %v, %v", c, err)
	}
	backups, _ := filepath.Glob(path + ".corrupt-*")
	if len(backups) != 1 {
		t.Fatalf("the corrupt cache was not preserved: %v", backups)
	}
	if got, err := os.ReadFile(backups[0]); err != nil || string(got) != "{not json" {
		t.Errorf("the corrupt cache was not preserved: %q, %v", got, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the corrupt file is still in place, so Save would overwrite it unpreserved")
	}
}

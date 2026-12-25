// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseBlameArgs(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("odd:3", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want blameOptions
	}{
		{[]string{"a.go"}, blameOptions{Path: "a.go"}},
		{[]string{"a.go:7", "--json"}, blameOptions{Path: "a.go", From: 7, To: 7, JSON: true}},
		{[]string{filepath.Join("d", "a.go") + ":7-9"}, blameOptions{Path: "d/a.go", From: 7, To: 9}},
		{[]string{"odd:3"}, blameOptions{Path: "odd:3"}},
	} {
		if got, err := parseBlameArgs(tc.args); err != nil || got != tc.want {
			t.Errorf("%v = %+v, %v", tc.args, got, err)
		}
	}
	for _, args := range [][]string{nil, {"a", "b"}, {"--x"}, {"a:0"}, {"a:9-3"}} {
		if _, err := parseBlameArgs(args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

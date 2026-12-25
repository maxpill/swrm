// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/store"
)

func TestMCPEditCommandKeepsExistingArgs(t *testing.T) {
	existing := store.MCPDef{Command: "npx", Args: []string{"-y", "server"}}
	got := mergeMCPEdit(existing, mcpWriteOptions{Name: "x", Command: "bunx"})
	if got.Command != "bunx" || !slices.Equal(got.Args, existing.Args) {
		t.Fatalf("edit --cmd = %+v", got)
	}
	if got := mergeMCPEdit(existing, mcpWriteOptions{Name: "x", URL: "https://m.io"}); got.URL != "https://m.io" || len(got.Args) != 0 {
		t.Fatalf("edit --url kept stdio args: %+v", got)
	}
}

func TestMergeMCPEditArgsAloneUpdatesArgs(t *testing.T) {
	existing := store.MCPDef{Command: "npx", Args: []string{"-y", "old"}, Env: []string{"K"}}
	got := mergeMCPEdit(existing, mcpWriteOptions{Name: "x", Args: []string{"-y", "new"}})
	if got.Command != "npx" || !slices.Equal(got.Args, []string{"-y", "new"}) || !slices.Equal(got.Env, []string{"K"}) {
		t.Errorf("--arg alone: %+v", got)
	}
	got = mergeMCPEdit(existing, mcpWriteOptions{Name: "x", Env: []string{"Z"}})
	if !slices.Equal(got.Args, existing.Args) || !slices.Equal(got.Env, []string{"Z"}) {
		t.Errorf("--env alone: %+v", got)
	}
}

func TestMCPAddRefusesExistingName(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := runMCPAdd([]string{"srv", "--cmd", "a"}, false); err != nil {
		t.Fatal(err)
	}
	if err := runMCPAdd([]string{"srv", "--cmd", "b"}, false); err == nil {
		t.Error("add over an existing server was accepted")
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/adapter/cursor"
	"github.com/maxpill/swrm/internal/adapter/opencode"
	"github.com/maxpill/swrm/internal/store"
)

// The keys each vendor's own file holds, read through its adapter.
func TestAdaptersNameTheirModelKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/settings.json", `{"model": "sonnet", "effortLevel": "high"}`)
	write("work/settings.json", `{"model": "opus"}`)
	write(".codex/config.toml", "model = \"gpt\"\nmodel_reasoning_effort = \"low\"\n")
	write("cwork/config.toml", "model = \"gpt-w\"\n")
	write(".config/opencode/opencode.json", `{"model": "mm/M4", "small_model": "x"}`)
	write(".gemini/antigravity-cli/settings.json", `{"model": "Gemini (High)"}`)
	all := []adapter.Adapter{&claude.Adapter{Home: filepath.Join(home, ".claude")}, &codex.Adapter{Home: filepath.Join(home, ".codex")},
		opencode.New(), antigravity.New(), cursor.New()}
	rows, err := store.Layout{Root: filepath.Join(home, "store")}.ModelRows(all, all, []store.ProfileHome{
		{CLI: "claude", Name: "work", Home: filepath.Join(home, "work")}, {CLI: "codex", Name: "work", Home: filepath.Join(home, "cwork")}})
	if err != nil {
		t.Fatal(err)
	}
	want := []store.ModelRow{
		{Target: "claude", CLI: store.ModelDef{Model: "sonnet", Effort: "high"}},
		{Target: "claude@work", CLI: store.ModelDef{Model: "opus"}},
		{Target: "codex", CLI: store.ModelDef{Model: "gpt", Effort: "low"}},
		{Target: "codex@work", CLI: store.ModelDef{Model: "gpt-w"}},
		{Target: "opencode", CLI: store.ModelDef{Model: "mm/M4"}},
		{Target: "antigravity", CLI: store.ModelDef{Model: "Gemini (High)"}},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i, r := range rows {
		r.Path = ""
		if r != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, r, want[i])
		}
	}
}

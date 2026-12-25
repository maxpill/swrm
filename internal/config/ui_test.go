// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"strings"
	"testing"
)

func TestAnUnparsableUIStateIsReportedEveryTimeAndNeverOverwritten(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	broken := []byte(`{"monthlyBudgetUsd": 200,}`)
	if err := os.WriteFile(UIStatePath(), broken, 0o644); err != nil {
		t.Fatal(err)
	}
	LoadUIState() // the TUI's own read must not use up the report
	for range 2 {
		if _, err := ReadUIState(); err == nil || !strings.Contains(err.Error(), UIStatePath()) {
			t.Fatalf("err = %v, want one naming the file", err)
		}
	}
	if err := UpdateUIState(func(s *UIState) { s.NewChatBackend = "claude" }); err == nil {
		t.Error("saved over a file it could not read")
	}
	if got, _ := os.ReadFile(UIStatePath()); string(got) != string(broken) {
		t.Errorf("ui.json was changed to %s", got)
	}
}

func TestUpdateUIStateKeepsTheOtherFields(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := (UIState{MonthlyBudgetUSD: 200}).Save(); err != nil {
		t.Fatal(err)
	}
	if err := UpdateUIState(func(s *UIState) { s.NewChatBackend = "claude" }); err != nil {
		t.Fatal(err)
	}
	if got := LoadUIState(); got.NewChatBackend != "claude" || got.MonthlyBudgetUSD != 200 {
		t.Errorf("state = %+v", got)
	}
}

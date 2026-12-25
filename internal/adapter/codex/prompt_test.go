// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"slices"
	"testing"
)

// A prompt starting with "-" was parsed as a flag by codex's clap.
func TestInitialPromptArgsEndsOptionsBeforeADashPrompt(t *testing.T) {
	a := &Adapter{}
	if got, _ := a.InitialPromptArgs("--help me"); !slices.Equal(got, []string{"--", "--help me"}) {
		t.Errorf("dash prompt = %q", got)
	}
	if got, _ := a.InitialPromptArgs("fix it"); !slices.Equal(got, []string{"fix it"}) {
		t.Errorf("plain prompt = %q", got)
	}
}

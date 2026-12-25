// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"slices"
	"testing"
)

// A prompt starting with "-" was parsed as a flag by claude's commander.
func TestInitialPromptArgsEndsOptionsBeforeADashPrompt(t *testing.T) {
	a := &Adapter{}
	if got, _ := a.InitialPromptArgs("--help me"); !slices.Equal(got, []string{"--", "--help me"}) {
		t.Errorf("dash prompt = %q", got)
	}
	if got, _ := a.InitialPromptArgs("fix it"); !slices.Equal(got, []string{"fix it"}) {
		t.Errorf("plain prompt = %q", got)
	}
}

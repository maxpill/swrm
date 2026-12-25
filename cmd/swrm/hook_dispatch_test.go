// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"testing"
)

// `swrm hook exec` runs before every agent tool call and answers for one CLI,
// so it builds that adapter alone, with the same hook spec the full registry has.
func TestHookBuildsOnlyTheCLIItAnswersFor(t *testing.T) {
	for _, id := range appRegistry.IDs() {
		reg := hookRegistry(id)
		if got := reg.IDs(); !slices.Equal(got, []string{id}) {
			t.Fatalf("hookRegistry(%q) holds %v", id, got)
		}
		a, _ := reg.ByID(id)
		full, _ := appRegistry.ByID(id)
		if a.ConfigTargets().Hooks.Contract != full.ConfigTargets().Hooks.Contract ||
			a.ConfigTargets().Hooks.Payload != full.ConfigTargets().Hooks.Payload ||
			a.ConfigTargets().Hooks.AskJSON != full.ConfigTargets().Hooks.AskJSON {
			t.Errorf("%s: the hook's spec differs from the registry's", id)
		}
	}
	if ids := hookRegistry("nosuchcli").IDs(); len(ids) != 0 {
		t.Errorf("an unknown CLI built %v", ids)
	}
}

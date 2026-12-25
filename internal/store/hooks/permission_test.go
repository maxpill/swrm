// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"reflect"
	"testing"
)

func TestPermissionEntries(t *testing.T) {
	p := &Policy{Rules: []Rule{
		{ID: "pip", Match: []string{"pip install*"}, Decision: Deny},
		{ID: "push", Match: []string{"git push *", "rm *"}, Decision: Ask},
		{ID: "rm", Match: []string{"rm *"}, Decision: Deny},
		{ID: "ls", Match: []string{"ls *"}, Decision: Allow},
		{ID: "re", Match: []string{"^curl .*\\|"}, MatchType: "regex", Decision: Deny},
		{ID: "claude-only", Match: []string{"npm *"}, Decision: Deny, Targets: []string{"claude"}},
		{ID: "oc-only", Match: []string{"yarn *"}, Decision: Ask, Targets: []string{"opencode"}},
		{ID: "dup", Match: []string{"pip install*"}, Decision: Ask},
	}}
	entries, skipped := p.PermissionEntries("opencode")
	want := []PermEntry{
		{"git push *", Ask},
		{"yarn *", Ask},
		{"pip install*", Deny},
		{"rm *", Deny},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Errorf("entries = %v, want %v", entries, want)
	}
	if !reflect.DeepEqual(skipped, []string{"re"}) {
		t.Errorf("skipped = %v, want [re]", skipped)
	}
}

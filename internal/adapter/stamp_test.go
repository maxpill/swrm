// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import "testing"

func TestStampAccountsOverridesStaleNames(t *testing.T) {
	s := []Session{
		{SourcePath: "/p/work/sessions/a.jsonl", Account: "old-name"},
		{SourcePath: "/default/sessions/b.jsonl", Account: "stale"},
		{SourcePath: "/p/work/opencode.db#ses_1"},
	}
	StampAccounts(s, map[string]string{"/p/work": "work"})
	if s[0].Account != "work" || s[1].Account != "" || s[2].Account != "work" {
		t.Fatalf("accounts = %q %q %q", s[0].Account, s[1].Account, s[2].Account)
	}
}

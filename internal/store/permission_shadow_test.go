// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The last match wins, so a later sibling that matches the shell tool undoes the guard.
func TestPermissionMapNotesALaterKeyThatBeatsTheGuard(t *testing.T) {
	cases := []struct {
		name, permission string
		shadowed         bool
		closed           bool // the shell is denied, so the policy's allow stays out
	}{
		{"star after bash", `{"bash":{"rm *":"deny"},"*":"allow"}`, true, false},
		{"shell after bash", `{"bash":{"rm *":"deny"},"shell":"ask"}`, true, false},
		{"shell map after bash", `{"bash":{"rm *":"deny"},"shell":{"rm x":"allow"}}`, true, false},
		{"wildcard after bash", `{"bash":{"rm *":"deny"},"sh*":"allow"}`, true, false},
		{"wildcard over the old name", `{"bash":{"rm *":"deny"},"ba?h":"allow"}`, true, false},
		{"star before bash", `{"*":"allow","bash":{"rm *":"deny"}}`, false, false},
		{"another tool after bash", `{"bash":{"rm *":"deny"},"edit":"allow","web*":"allow"}`, false, false},
		{"a stricter key after bash", `{"bash":{"rm *":"deny"},"*":"deny"}`, false, true},
		{"no bash yet: the run is appended last", `{"*":"allow"}`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := testLayout(t)
			tg := permTarget(t, l, permPolicy, `{"permission":`+c.permission+`}`)
			dry, err := l.SyncPermissionMap("opencode", tg, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			r, err := l.SyncPermissionMap("opencode", tg, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			again, err := l.SyncPermissionMap("opencode", tg, r.Items, false)
			if err != nil {
				t.Fatal(err)
			}
			for run, got := range map[string]PermissionMapResult{"dry": dry, "first": r, "second": again} {
				want := 0
				if c.shadowed || c.closed {
					want = 1
				}
				if got.Shadowed != c.shadowed || len(got.Notes) != want {
					t.Errorf("%s run: shadowed = %v, notes = %q, want shadowed %v", run, got.Shadowed, got.Notes, c.shadowed)
				}
			}
			if again.Changed {
				t.Error("second sync changed the file")
			}
			var keys []string
			data, _ := os.ReadFile(tg.Hooks.ConfigPath)
			order, err := keyOrderOf(data)
			if err != nil {
				t.Fatal(err)
			}
			before, err := keyOrderOf([]byte(c.permission))
			if err != nil {
				t.Fatal(err)
			}
			keys = order.sub["permission"].keys
			if strings.Join(keys[:len(before.keys)], " ") != strings.Join(before.keys, " ") {
				t.Errorf("the user's keys were reordered: %v, had %v", keys, before.keys)
			}
		})
	}
}

// OpenCode reads opencode.jsonc after opencode.json, so its rules come last.
func TestPermissionMapNotesAPermissionInOpencodeJSONC(t *testing.T) {
	cases := []struct {
		name, jsonc string
		shadowed    bool
	}{
		{"bash", "{\n  // mine \"x\"\n  \"permission\": {\"bash\": \"allow\",}, /* end */\n}\n", true},
		{"star", `{"permission":{"*":"ask"}}`, true},
		{"one string", `{"permission":"allow"}`, true},
		{"2.x list", `{"permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`, true},
		{"another tool", `{"permission":{"edit":"allow"}}`, false},
		{"a url holding //", `{"$schema":"https://opencode.ai/config.json","model":"x"}`, false},
		{"empty", ``, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := testLayout(t)
			tg := permTarget(t, l, permPolicy, `{"permission":{"bash":{"rm *":"deny"}}}`)
			jsonc := filepath.Join(filepath.Dir(tg.Hooks.ConfigPath), "opencode.jsonc")
			writeFile(t, jsonc, c.jsonc)
			r, err := l.SyncPermissionMap("opencode", tg, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if r.Shadowed != c.shadowed || (len(r.Notes) == 1) != c.shadowed {
				t.Fatalf("shadowed = %v, notes = %q, want %v", r.Shadowed, r.Notes, c.shadowed)
			}
			if c.shadowed && !strings.Contains(r.Notes[0], jsonc) {
				t.Errorf("note does not name the file: %q", r.Notes[0])
			}
			if got, _ := os.ReadFile(jsonc); string(got) != c.jsonc {
				t.Error("opencode.jsonc was written")
			}
		})
	}
}

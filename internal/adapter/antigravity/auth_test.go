// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestParseLoginStatus(t *testing.T) {
	for _, tc := range []struct {
		text    string
		code    int
		want    adapter.Auth
		wantErr bool
	}{
		{text: "Signed in as dev@example.com (Google OAuth).\n", want: adapter.Auth{SignedIn: true, Account: "dev@example.com"}},
		{text: "Error: not signed in; run 'agy login' to sign in\n", code: 1},
		{text: "Error: unknown flag: --status\n", code: 1, wantErr: true},
		{text: "", code: 137, wantErr: true},
	} {
		got, err := parseLoginStatus(tc.text, tc.code)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("parseLoginStatus(%q) = %+v, %v", tc.text, got, err)
		}
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// A legacy session file's times are epoch milliseconds a vendor wrote; one JSON
// cannot hold stops the session cache from saving.
func FuzzLegacySessionTimes(f *testing.F) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "storage", "session", "global", "ses_test123.json"))
	if err != nil {
		f.Fatal(err)
	}
	for _, seed := range []string{
		string(fixture),
		`{"id":"ses_far","title":"t","time":{"created":4611686018427387904,"updated":-4611686018427387904}}`,
		`{"id":"ses_x","title":"t","time":{"created":1e30}}`,
		`{"id":"ses_x","title":"t"}`, `{`, `null`, ``,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		data := t.TempDir()
		dir := filepath.Join(data, "storage", "session", "global")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ses_fuzz.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := (&Adapter{DataDir: data}).ListSessions(context.Background(), adapter.ListOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := json.Marshal(got); err != nil {
			t.Errorf("sessions do not marshal: %v", err)
		}
	})
}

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

func TestLegacyTimeOutOfRangeIsZero(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "storage", "session", "global")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"id":"ses_far","directory":"/w","title":"Far future","time":{"created":4611686018427387904,"updated":1769699616011}}`
	if err := os.WriteFile(filepath.Join(dir, "ses_far.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (&Adapter{DataDir: data}).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("sessions do not marshal: %v", err)
	}
	if !got[0].CreatedAt.IsZero() || got[0].LastActiveAt.IsZero() {
		t.Errorf("created %v, last %v: want the bad time zeroed and the good one kept", got[0].CreatedAt, got[0].LastActiveAt)
	}
}

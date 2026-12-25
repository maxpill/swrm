// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestParseAuthList(t *testing.T) {
	got, err := parseAuthList([]byte(`[{"id":"zai","name":"Z.ai","connections":[{"type":"credential","id":"c1","label":"key","method":"key"}]},
		{"id":"cerebras","name":"Cerebras","connections":[{"type":"env","name":"CEREBRAS_API_KEY"}]},{"id":"idle","connections":[]}]`))
	if err != nil || got != (adapter.Auth{SignedIn: true, Detail: "cerebras, zai"}) {
		t.Errorf("got %+v %v", got, err)
	}
	if got, err := parseAuthList([]byte("[]\n")); err != nil || got.SignedIn {
		t.Errorf("no providers: %+v %v", got, err)
	}
	if _, err := parseAuthList([]byte("┌ Credentials")); err == nil {
		t.Error("1.x's decorated text read as a list")
	}
}

func TestAuthStatusIsUnknownOnOpenCode1(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 1.4.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Adapter{Bin: bin}).AuthStatus(t.Context(), os.Environ()); !errors.Is(err, adapter.ErrNotSupported) {
		t.Errorf("err = %v, want ErrNotSupported", err)
	}
}

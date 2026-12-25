// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package search

import (
	"bytes"
	"context"
	"encoding/gob"
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

// search.gob is read on every search and TUI start; one written by a bug, a
// crash or another build must not panic Search or the next Update, even with
// postings that point past Docs.
func FuzzLoadedIndex(f *testing.F) {
	f.Setenv("SWRM_HOME", f.TempDir())
	saved := adapter.All()
	adapter.Register(&textAdapter{id: "fixt", bodies: map[string]string{"a": "the pricing table", "b": "gardening"}})
	f.Cleanup(func() { adapter.Reset(saved) })

	for _, idx := range []*Index{
		{Version: indexVersion, Docs: []Doc{{CLI: "fixt", SessionID: "a", SourcePath: "/tmp/a", Fingerprint: "fp-a"}},
			Postings: map[string][]uint32{"pricing": {0, 7, 1<<32 - 1}, "table": {3}}},
		{Version: indexVersion, Postings: map[string][]uint32{"pricing": {0}}},
		{Version: indexVersion, Docs: []Doc{{CLI: "fixt", SessionID: "a", Fingerprint: "fp-a"}, {CLI: "fixt", SessionID: "a", Fingerprint: "fp-a"}},
			Postings: map[string][]uint32{"pri": {1, 0, 1}}},
	} {
		var buf bytes.Buffer
		if err := gob.NewEncoder(&buf).Encode(idx); err != nil {
			f.Fatal(err)
		}
		f.Add(buf.Bytes(), "pricing")
	}
	f.Add([]byte("not gob"), "cli:fixt")

	f.Fuzz(func(t *testing.T, data []byte, query string) {
		if err := os.MkdirAll(config.CacheDir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(indexPath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		idx := Load()
		q, _ := ParseQuery(query)
		idx.SearchQueryTotal(q, 10)
		var sessions []adapter.Session
		for _, d := range idx.Docs {
			sessions = append(sessions, adapter.Session{CLI: "fixt", ID: d.SessionID, SourcePath: "/tmp/" + d.SessionID, Fingerprint: d.Fingerprint})
		}
		next, _, _ := Update(context.Background(), sessions)
		next.SearchQueryTotal(q, 10)
	})
}

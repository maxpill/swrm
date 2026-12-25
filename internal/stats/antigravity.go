// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/antigravity"
	_ "modernc.org/sqlite"
)

// parseAntigravityUsage: one record per response in a conversation database,
// keyed to that conversation; a sub-agent's root is applied when read, since
// its summary row can land after the conversation's last write.
func parseAntigravityUsage(path string, created time.Time) ([]Record, error) {
	resp, err := antigravity.ReadResponseUsage(context.Background(), path, created)
	if err != nil {
		return nil, err
	}
	sess := "antigravity/" + agyConversation(path)
	out := make([]Record, 0, len(resp))
	for _, r := range resp {
		out = append(out, Record{
			Client: "antigravity", Model: r.Model, Time: r.At,
			Input: r.Input, Output: r.Output, CacheRead: r.CacheRead, CacheWrite: r.CacheWrite,
			Session: sess, DedupKey: "antigravity/" + r.ID, Messages: 1,
		})
	}
	return out, nil
}

// agyConversation is the id of conversations/<id>.db.
func agyConversation(path string) string { return strings.TrimSuffix(filepath.Base(path), ".db") }

// readAgyIndex is home's summaries index: the cached one while the database is
// unchanged or gone, else a fresh read. changed says whether what it holds
// moved; a new fingerprint alone waits for the next write. On error the cached
// index comes back as it was.
func readAgyIndex(ctx context.Context, home string, cached agyIndex) (agyIndex, bool, error) {
	path := filepath.Join(home, "conversation_summaries.db")
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cached, false, nil
	}
	if err != nil {
		return cached, false, err
	}
	fp := adapter.DBFingerprint(path, st)
	if fp == cached.Fingerprint {
		return cached, false, nil
	}
	convs, err := antigravity.Conversations(ctx, home)
	if err != nil {
		return cached, false, err
	}
	idx := agyIndex{Fingerprint: fp, Parents: map[string]string{}, Created: map[string]time.Time{}}
	for id, c := range convs {
		if c.Parent != "" {
			idx.Parents[id] = c.Parent
		}
		if !c.Created.IsZero() {
			idx.Created[id] = c.Created
		}
	}
	for id, p := range cached.Parents {
		if _, ok := idx.Parents[id]; !ok {
			idx.Parents[id] = p
		}
	}
	changed := !maps.Equal(idx.Parents, cached.Parents) || !maps.EqualFunc(idx.Created, cached.Created, time.Time.Equal)
	return idx, changed, nil
}

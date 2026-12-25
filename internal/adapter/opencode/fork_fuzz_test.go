// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// exportIDs reads, at the positions a re-mint rewrites, the ids a document
// defines (session, messages, 1.x parts), the ids it refers to and the
// messages' parents, plus how many messages it holds.
func exportIDs(doc []byte, v2 bool) (defined, msgIDs, refs, parents []string, n int) {
	str := func(v any) string { s, _ := v.(string); return s }
	var root map[string]any
	if json.NewDecoder(bytes.NewReader(doc)).Decode(&root) != nil {
		return
	}
	info, _ := root["info"].(map[string]any)
	defined = append(defined, str(info["id"]))
	msgs, _ := root["messages"].([]any)
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if v2 {
			msgIDs = append(msgIDs, str(mm["id"]))
			continue
		}
		mi, _ := mm["info"].(map[string]any)
		msgIDs = append(msgIDs, str(mi["id"]))
		refs = append(refs, str(mi["sessionID"]))
		parents = append(parents, str(mi["parentID"]))
		parts, _ := mm["parts"].([]any)
		for _, p := range parts {
			pm, _ := p.(map[string]any)
			defined = append(defined, str(pm["id"]))
			refs = append(refs, str(pm["sessionID"]), str(pm["messageID"]))
		}
	}
	return append(defined, msgIDs...), msgIDs, refs, parents, len(msgs)
}

func FuzzForkExport(f *testing.F) {
	r := adapter.SeedRequest{Cwd: "/w", Title: "t", Now: time.UnixMilli(1_790_000_000_000),
		Turns: []adapter.SeedTurn{{User: true, Text: "hi"}, {Text: "hello"}, {User: true, Text: "more"}, {Text: "ok"}}}
	v1, _ := json.Marshal(seedDocument(r))
	v2, _ := json.Marshal(seedDocumentV2(r))
	for _, doc := range [][]byte{v1, v2} {
		_, ids, _, _, _ := exportIDs(doc, bytes.Equal(doc, v2))
		f.Add(doc, ids[1])
	}
	f.Add([]byte(`{"info":{"id":"s"},"messages":[{"info":{"id":"m","parentID":"m","sessionID":"s"},"parts":[{"id":"p","messageID":"m"}]}]}`), "m")
	f.Add([]byte(`{"info":{"id":"s"},"messages":[{"id":"m","time":{"created":2}},{"id":"n","time":{"created":1}}]} x`), "n")

	versions := []struct {
		v2       bool
		truncate func([]byte, string) ([]byte, int, error)
		remint   func([]byte) ([]byte, error)
	}{{false, truncateExport, remintExport}, {true, truncateExportV2, remintExportV2}}
	f.Fuzz(func(t *testing.T, doc []byte, anchor string) {
		for _, v := range versions {
			out, kept, err := v.truncate(doc, anchor)
			if err != nil || kept == 0 {
				out = doc
			} else {
				if !json.Valid(out) {
					t.Fatalf("v2=%v truncate wrote invalid JSON: %q", v.v2, out)
				}
				if _, _, _, _, n := exportIDs(doc, v.v2); kept > n {
					t.Fatalf("v2=%v kept %d of %d messages", v.v2, kept, n)
				}
			}
			reminted, err := v.remint(out)
			if err != nil {
				continue
			}
			if !json.Valid(reminted) {
				t.Fatalf("v2=%v remint wrote invalid JSON: %q", v.v2, reminted)
			}
			was, wasMsg, _, _, _ := exportIDs(out, v.v2)
			defined, _, refs, parents, _ := exportIDs(reminted, v.v2)
			for _, id := range append(defined, refs...) {
				if id != "" && slices.Contains(was, id) {
					t.Fatalf("v2=%v id %q survived the re-mint: %s", v.v2, id, reminted)
				}
			}
			for _, id := range parents {
				if id != "" && slices.Contains(wasMsg, id) {
					t.Fatalf("v2=%v parent %q survived the re-mint: %s", v.v2, id, reminted)
				}
			}
		}
	})
}

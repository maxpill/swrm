// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"

	"github.com/maxpill/swrm/internal/adapter"
)

// ShapeOf is the union of keys per record kind: each line's top-level keys,
// plus the payload keys of the kinds Seed writes.
func (a *Adapter) ShapeOf(path string) (adapter.Shape, error) {
	sets := map[string]map[string]bool{}
	note := func(kind string, m map[string]json.RawMessage) {
		if sets[kind] == nil {
			sets[kind] = map[string]bool{}
		}
		for k := range m {
			sets[kind][k] = true
		}
	}
	err := adapter.EachLine(context.Background(), path, func(_ int, line []byte) {
		var rec map[string]json.RawMessage
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		note("line", rec)
		var typ, sub string
		_ = json.Unmarshal(rec["type"], &typ)
		var payload map[string]json.RawMessage
		if json.Unmarshal(rec["payload"], &payload) != nil {
			return
		}
		_ = json.Unmarshal(payload["type"], &sub)
		switch {
		case typ == "session_meta":
			// git is written only inside a repository, so its absence says nothing.
			delete(payload, "git")
			note("session_meta", payload)
		case typ == "response_item" && sub == "message":
			note("response_item.message", payload)
		case typ == "event_msg" && (sub == "task_started" || sub == "item_completed" || sub == "task_complete"):
			note("event_msg."+sub, payload)
		}
	})
	if err != nil {
		return nil, err
	}
	return adapter.ShapeFromSets(sets), nil
}

// ReferenceSession is the newest rollout under the home env names that Codex
// itself wrote: not exclude, not one of swrm's own seeds.
func (a *Adapter) ReferenceSession(env []string, exclude string) (string, bool) {
	files, _, err := rolloutFiles(a.homeFor(env))
	if err != nil {
		return "", false
	}
	return adapter.NewestFile(files, func(f string) bool { return f != exclude && !seededBySwrm(f) })
}

// seededBySwrm reads only the first line, the session_meta header.
func seededBySwrm(path string) bool {
	first, err := adapter.FirstLine(path)
	if err != nil {
		return false
	}
	var l rolloutLine
	if json.Unmarshal(first, &l) != nil || l.Type != "session_meta" {
		return false
	}
	var m struct {
		Originator string `json:"originator"`
	}
	return json.Unmarshal(l.Payload, &m) == nil && m.Originator == "swrm"
}

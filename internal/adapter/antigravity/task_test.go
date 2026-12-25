// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func TestTask(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	conformance.Task(t, a, "02c8c85c-cc88-4cea-80d3-e403f46677a7", "PLUM")
	spec, _ := a.TaskCommand(adapter.TaskOptions{Dir: "/w"})
	i := slices.Index(spec.Args, "--settings")
	if i < 0 || !json.Valid([]byte(spec.Args[i+1])) {
		t.Fatalf("a read-only task has no deny rules: %q", spec.Args)
	}
	ev := a.ParseTaskEvent([]byte(`{"event":"result","result":{"conversation_id":"","status":"ERROR","error":"quota"}}`))
	if !ev.Done || ev.Err != "quota" {
		t.Errorf("%+v", ev)
	}
}

// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"errors"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func TestTask(t *testing.T) {
	a := fixtureAdapter(t)
	t.Setenv("SWRM_FAKE_OPENCODE_VERSION", "2.5.1")
	conformance.Task(t, a, "ses_d53951f8fffeiQIRo5F6jO8Crk", "PLUM")
	for _, access := range []adapter.Access{adapter.ReadOnly, adapter.Write} {
		if _, err := a.TaskCommand(adapter.TaskOptions{Dir: "/w", Access: access}); !errors.Is(err, adapter.ErrNotSupported) {
			t.Errorf("access %d: %v", access, err)
		}
	}
	spec, _ := a.TaskCommand(adapter.TaskOptions{Dir: "/w", Access: adapter.Full})
	if !slices.Contains(spec.Args, "--standalone") {
		t.Errorf("the turn may start the shared server: %q", spec.Args)
	}
}

func TestTaskFailure(t *testing.T) {
	line := `{"type":"error","sessionID":"ses_1","error":{"type":"provider.quota","message":"Payment required","status":402}}`
	if ev := (&Adapter{}).ParseTaskEvent([]byte(line)); !ev.Done || ev.Err != "Payment required" || ev.SessionID != "ses_1" {
		t.Errorf("%+v", ev)
	}
}

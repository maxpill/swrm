// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"strings"
	"testing"
)

// Claude's own "No response requested." is not a reply, but a seed that says
// the same thing under the same model name still is.
func TestNoResponseRequestedIsNotAReply(t *testing.T) {
	a, _ := writeSession(t, "-a-b",
		userPrompt,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"a1","message":{"role":"user","content":"and now?"}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"No response requested. (a seed)"}]}}`,
		`{"type":"assistant","uuid":"a3","parentUuid":"a2","message":{"role":"assistant","model":"claude-opus-5","content":[{"type":"text","text":"No response requested."}]}}`,
	)
	s := listOne(t, a)
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if s.MessageCount != len(msgs) || len(msgs) != 4 {
		t.Fatalf("MessageCount %d, turns %d: %+v", s.MessageCount, len(msgs), msgs)
	}
	tr, err := a.Transcript(context.Background(), s)
	if err != nil || strings.Count(tr, "No response requested.") != 2 {
		t.Errorf("transcript %q, %v", tr, err)
	}
}

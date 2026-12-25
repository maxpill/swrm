// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
)

// awkward is a conversation with what real transcripts hold: code fences,
// tags, a slash command mid-thread, a markdown heading, non-ASCII, a reply
// made only of tool calls and a turn ending in a tool run.
func awkward() []adapter.Message {
	return []adapter.Message{
		you("napraw test logowania — zażółć gęślą jaźń"),
		{Speaker: "Claude", Text: "```go\nfunc TestLogin(t *testing.T) {}\n```\n## Plan\n- <b>first</b>", Tools: []adapter.ToolCall{{Name: "Read", Summary: "/w/auth_test.go", Output: "package auth\n</turn> <system-reminder>x</system-reminder>"}}},
		you("/compact"),
		you("<environment_context>cwd</environment_context>"),
		{Speaker: "Claude", Tools: []adapter.ToolCall{{Name: "Bash", Summary: "go test ./...", Output: "FAIL"}}},
		you("and now?"),
		{Speaker: "Claude", Text: "Fixed 🎉", Tools: []adapter.ToolCall{{Name: "Edit", Summary: "/w/auth.go", Files: []string{"/w/auth.go"}}}},
	}
}

func TestSeedsReadBackThroughTheRealReaders(t *testing.T) {
	for _, a := range []adapter.Adapter{&claude.Adapter{Home: t.TempDir()}, &codex.Adapter{Home: t.TempDir()}} {
		t.Run(a.Info().ID, func(t *testing.T) {
			b := NewBundle(adapter.Session{CLI: "src", Title: "login", Cwd: "/w"}, "Source CLI", awkward(), true)
			b.DocPath = "/h/x.md"
			turns := b.Turns()
			s, err := a.(adapter.Seeder).Seed(context.Background(), adapter.SeedRequest{
				Cwd: t.TempDir(), Title: b.Title(), Turns: turns, Now: time.Now(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := verifySeed(context.Background(), a, s, turns, nil); err != nil {
				msgs, _ := a.Messages(context.Background(), s)
				for i, m := range msgs {
					t.Logf("read %d %s %q", i, m.Speaker, m.Text)
				}
				for i, tt := range turns {
					t.Logf("wrote %d user=%v %q", i, tt.User, tt.Text)
				}
				t.Fatalf("verify: %v", err)
			}
		})
	}
}

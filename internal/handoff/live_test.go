// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/adapter/opencode"
)

// TestLiveSeedsResume is the probe behind every SeedVerifiedThrough: it writes
// a session with swrm's own writer into the installed CLI's real home, resumes
// it headless, and asks about something only the history holds. One cheap
// model call per CLI, so it runs only on request — before a release and when
// a vendor CLI updates:
//
//	SWRM_LIVE_HANDOFF=1 go test ./internal/handoff -run Live -v
//
// Every session it writes is removed through Unseed, pass or fail.
func TestLiveSeedsResume(t *testing.T) {
	if os.Getenv("SWRM_LIVE_HANDOFF") != "1" {
		t.Skip("set SWRM_LIVE_HANDOFF=1 to resume seeded sessions in the installed CLIs")
	}
	t.Setenv("HOME", realHome)
	const question = "What codename did you give me earlier, and what did the ls you ran list? Answer in one short line."
	cases := []struct {
		a      adapter.Adapter
		resume func(id string) []string
	}{
		{claude.New(), func(id string) []string { return []string{"-p", "--model", "haiku", "--resume", id, question} }},
		{codex.New(), func(id string) []string { return []string{"exec", "--skip-git-repo-check", "resume", id, question} }},
		{opencode.New(), func(id string) []string {
			// SWRM_LIVE_OPENCODE_MODEL (provider/model#variant) replaces a default model the provider rejects.
			if m := os.Getenv("SWRM_LIVE_OPENCODE_MODEL"); m != "" {
				return []string{"run", "-m", m, "-s", id, question}
			}
			return []string{"run", "-s", id, question}
		}},
	}
	for _, c := range cases {
		t.Run(c.a.Info().ID, func(t *testing.T) {
			det, err := c.a.Detect(context.Background())
			if err != nil || !det.Installed {
				t.Skipf("%s is not installed", c.a.Info().ID)
			}
			msgs := []adapter.Message{
				you("pick a project codename for me"),
				{Speaker: "Assistant", Text: "The codename is HELIOTROPE.", Tools: []adapter.ToolCall{{Name: "Bash", Summary: "ls", Output: "README.md\nPLUTONIUM.txt"}}},
			}
			b := NewBundle(adapter.Session{CLI: "src", Title: "live handoff probe"}, "Another CLI", msgs, true)
			turns := b.Turns()
			cwd := t.TempDir()
			sd := c.a.(adapter.Seeder)
			s, err := sd.Seed(context.Background(), adapter.SeedRequest{Cwd: cwd, Title: b.Title(), Turns: turns, Version: det.Version, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				// Resuming made the CLI index the session, so where it can be
				// asked to forget one, it is; otherwise the file goes.
				var err error
				if c.a.Capabilities().Delete {
					err = c.a.Delete(context.Background(), s)
				} else {
					err = sd.Unseed(context.Background(), s, nil)
				}
				if err != nil {
					t.Errorf("cleaning up %s: %v", s.ID, err)
				}
			})
			if err := verifySeed(context.Background(), c.a, s, turns, nil); err != nil {
				t.Fatalf("verify: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, det.BinaryPath, c.resume(s.ID)...)
			cmd.Dir = s.Cwd
			out, err := cmd.Output()
			answer := strings.TrimSpace(string(out))
			t.Logf("%s %s answered: %s", c.a.Info().ID, adapter.VersionToken(det.Version), answer)
			if err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					t.Logf("stderr: %s", exit.Stderr)
				}
				t.Fatalf("resume: %v", err)
			}
			if !strings.Contains(strings.ToUpper(answer), "HELIOTROPE") || !strings.Contains(strings.ToUpper(answer), "PLUTONIUM") {
				t.Fatalf("the model did not read the seeded history")
			}
		})
	}
}

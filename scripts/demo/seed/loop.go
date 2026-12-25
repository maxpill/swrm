// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/loop"
)

// loops writes a loop that runs and one that ended, and holds the first one's
// lock while the pictures are taken: the lock is what makes it run.
func loops(home string) {
	now := time.Now()
	slug := filepath.Join(home, "code", "slug")
	state := filepath.Join(home, ".config/swrm/state/loop")
	agent := func(name, cli, profile string) loop.Agent {
		return loop.Agent{Name: name, CLI: cli, Profile: profile, Dir: slug}
	}
	save := func(l loop.Loop, s loop.Status, rounds ...loop.Round) {
		dir := filepath.Join(state, l.ID)
		writeJSON(filepath.Join(dir, "loop.json"), l)
		writeJSON(filepath.Join(dir, "status.json"), s)
		lines := make([]object, len(rounds))
		for i, r := range rounds {
			lines[i] = object{"agent": r.Agent, "n": r.N, "started": r.Started, "took": r.Took, "answer": r.Answer}
		}
		writeLines(filepath.Join(dir, "rounds.jsonl"), now, lines)
	}
	save(loop.Loop{
		ID: "update-the-docs", Prompt: "Compare one page of docs/ with the code and correct what is out of date.", Dir: filepath.Join(home, "code", "importer"),
		Agents: []loop.Agent{agent("codex", "codex", "standard")}, Started: now.Add(-31 * time.Hour), UntilDone: true,
	}, loop.Status{Ended: now.Add(-26 * time.Hour), Agents: []loop.AgentStatus{{State: loop.Ended, Round: 9, OK: 9, Note: "says it is done"}}},
		loop.Round{Agent: "codex", N: 9, Started: now.Add(-26 * time.Hour), Took: 3 * time.Minute, Answer: "Every page matches the code now."})

	const id = "find-the-slowest"
	save(loop.Loop{
		ID: id, Race: id, Dir: slug, Awake: true, Started: now.Add(-5 * time.Hour), Until: now.Add(3 * time.Hour).Truncate(time.Hour),
		Prompt: "Find the slowest test and make it faster without checking less.\nRun all tests, commit, and note the result in NOTES.md for the next round.",
		Agents: []loop.Agent{agent("claude@work", "claude", "work"), agent("claude@work-2", "claude", "work"), agent("codex", "codex", "standard")},
	}, loop.Status{PID: 1, Agents: []loop.AgentStatus{
		{State: loop.Working, Round: 14, OK: 14, Since: now.Add(-4 * time.Minute), Note: "Bash go test ./..."},
		{State: loop.Working, Round: 12, OK: 11, Failed: 1, Since: now.Add(-9 * time.Minute), Note: "Edit slug_test.go"},
		{State: loop.Waiting, Round: 8, OK: 8, Until: now.Add(50 * time.Minute), Note: "codex@standard: session at 96% of the plan"},
	}},
		loop.Round{Agent: "codex", N: 8, Started: now.Add(-37 * time.Minute), Took: 21 * time.Minute, Answer: "The tests share one fixture now: 3.8 s instead of 11.2 s. All of them pass."},
		loop.Round{Agent: "claude@work-2", N: 12, Started: now.Add(-22 * time.Minute), Took: 12 * time.Minute, Answer: "TestRetry no longer sleeps between attempts. It takes 0.1 s instead of 6 s."},
		loop.Round{Agent: "claude@work", N: 14, Started: now.Add(-19 * time.Minute), Took: 14 * time.Minute, Answer: "TestWatch waits for the event and not for two seconds. All tests pass, commit 4f1c2ab."})
	_, err := filelock.Acquire(context.Background(), filepath.Join(state, id, "lock"))
	must(err)
	time.Sleep(15 * time.Minute)
}

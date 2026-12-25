// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/guard"
)

// summarizeBudget caps the earlier turns sent to be summarized, newest kept,
// so a long conversation still fits the summarizing model's window.
const summarizeBudget = 300_000

const summarizeTimeout = 3 * time.Minute

const summaryPrompt = `Summarize the earlier part of a coding conversation, given below, so another agent can continue the work. The most recent turns are not included; the agent will see them verbatim.

Write these sections, concise and specific — exact paths, names, commands and numbers:
1. Primary request and intent
2. Key decisions and technical concepts
3. Files and code: each path, what changed and why
4. Errors and how they were fixed
5. Pending tasks
6. State of the work at the end of this part

Reply with the summary only, no preamble. Do not run any tools.

`

// Summarize has the target CLI, headless and in the target's environment,
// write the account of the turns the bundle leaves out. The target does it
// because the usual reason to hand off is that the source is out of quota.
func Summarize(ctx context.Context, req Request) (string, error) {
	b := NewBundle(req.Session, req.Source, req.Msgs, req.Full)
	if b.Omitted == 0 {
		return "", errors.New("every turn is carried verbatim; there is nothing to summarize")
	}
	a, ok := adapter.ByID(req.Target.CLI)
	if !ok {
		return "", fmt.Errorf("no adapter for %s", req.Target.CLI)
	}
	h, ok := a.(adapter.Headless)
	if !ok {
		return "", fmt.Errorf("%s cannot run a prompt headless", a.Info().DisplayName)
	}
	cwd, _, err := workdir(req)
	if err != nil {
		return "", err
	}
	env, _, err := resolveTarget(req.Target, cwd)
	if err != nil {
		return "", err
	}
	if r := guard.CheckAll(ctx, req.Target.CLI, env); r.Level == guard.Block {
		return "", errors.New(r.Message)
	}
	spec, err := h.HeadlessCommand(cwd)
	if err != nil {
		return "", err
	}

	earlier := b.All[:len(b.All)-len(b.tail())]
	earlier = newest(earlier, summarizeBudget)
	doc := Render(req.Session, b.Source, earlier, earlier, 0)

	ctx, cancel := context.WithTimeout(ctx, summarizeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.Cmd, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(summaryPrompt + doc)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := adapter.Output(cmd)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s: %w: %s", a.Info().DisplayName, err, adapter.Truncate(strings.TrimSpace(errOut.String()), 300))
	}
	summary := strings.TrimSpace(string(out))
	if summary == "" {
		return "", fmt.Errorf("%s returned no summary", a.Info().DisplayName)
	}
	return summary, nil
}

// newest is msgs when they fit budget bytes. Otherwise it is the task
// (cut like Select cuts it) and the longest suffix after it that fits — at
// least the newest message, cut to fit — so the model never gets an empty
// document whose summary would replace the list of earlier requests.
func newest(msgs []adapter.Message, budget int) []adapter.Message {
	total := 0
	for _, m := range msgs {
		total += cost(m, nil)
	}
	if total <= budget {
		return msgs
	}
	var out []adapter.Message
	first := firstUser(msgs)
	if first >= 0 {
		task := msgs[first]
		task.Text = cutMiddle(task.Text, lastRequestRunes, "")
		out = append(out, task)
		budget -= cost(task, nil)
	}
	start, used := len(msgs), 0
	for i := len(msgs) - 1; i > first; i-- {
		if used += cost(msgs[i], nil); used > budget {
			break
		}
		start = i
	}
	if start == len(msgs) && len(msgs)-1 > first {
		m := msgs[len(msgs)-1]
		m.Text = cutMiddle(m.Text, max(budget-cost(m, nil)+len(m.Text), lastRequestRunes), "")
		return append(out, m)
	}
	return append(out, msgs[start:]...)
}

<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Race and blame

## Race: one task, several agents

```sh
swrm race "make the importer stream large files" claude codex@work --test "go test ./..."
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/race-dark.svg">
  <img alt="One task goes to three agents, each in its own worktree. Two pass the tests, and one result is staged in your checkout." src="assets/race-light.svg">
</picture>

Each agent gets a git worktree and a branch of its own, so they do not get in each other's way or in yours. In Ghostty and Terminal.app each one opens in a new tab. In other terminals swrm prints the commands to run.

```sh
swrm race list
swrm race show <id> --test          # state, time, cost, changes and test results
swrm race diff <id> codex@work
swrm race pick <id> codex@work      # stage its changes here; you make the commit
swrm race clean <id>                # remove the worktrees and branches
```

`pick` changes nothing when the result conflicts with your checkout. `clean` refuses while an agent still runs or holds work you did not take. The conversations stay in the session list.

To give a task to several agents again and again, for a whole night, use a [loop](loop.md).

![A race from start to finish: the results with test outcomes, the pick, then blame on the changed file](assets/race.gif)

## Blame: who wrote this line

```sh
swrm blame internal/server.go
swrm blame internal/server.go:40-60
```

For each line you get the conversation and the prompt that produced it. swrm compares `git blame` with the edits recorded in your transcripts, so there is nothing to install in the repository.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/blame-dark.svg">
  <img alt="Lines of a Go file lead to the conversations that wrote them, each marked exact, likely or near. One line has no conversation." src="assets/blame-light.svg">
</picture>

| Match    | Meaning                                                                               |
| -------- | ------------------------------------------------------------------------------------- |
| `exact`  | the conversation recorded this edit                                                   |
| `likely` | the line is in a shell command that names the file, or only its spacing differs       |
| `near`   | a line too short to trace, such as a bracket; taken from its neighbours               |

A line without a match shows only its commit. Changes made by a formatter, or by a command that does not contain the text, leave no trace.

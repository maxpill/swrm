<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# One agent asking another

`swrm ask` runs a single task in another CLI and prints the answer. You can call it, and so can an agent.

```sh
swrm ask codex "is this migration safe to run twice?"
git diff | swrm ask claude@work "review this diff" -       # - adds stdin to the task
swrm ask --continue codex/<id> "and what about an empty table?"
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/ask-dark.svg">
  <img alt="Claude asks Codex, Codex asks Antigravity, and the answers come back. A third level is refused." src="assets/ask-light.svg">
</picture>

It works with Claude Code, Codex and Antigravity. The task uses the profile, plan and guard that you already set up, and its conversation shows up in the session list.

| Option          | Effect                                               |
| --------------- | ---------------------------------------------------- |
| `--write`       | let the agent change files; without it, it only reads |
| `--dir DIR`     | the folder to work in                                |
| `--timeout 20m` | how long to wait                                     |
| `--json`        | the answer and the reference to continue it          |

Without `--write`, the CLI's own switches keep the task read-only; it is not just asked to behave. Only one writing task can run in a folder at a time, and agents can ask each other at most two levels deep. To repeat a prompt unattended, use a [loop](loop.md).

**Read-only is not private.** The agent can read any file that you can.

## A2A

`swrm a2a serve` offers a CLI over the open [A2A protocol](https://a2a-protocol.org), so other tools can send it tasks:

```sh
swrm a2a serve claude --dir ~/code/project
swrm ask http://127.0.0.1:7420 "where is the retry logic?"
```

The server listens on `127.0.0.1` only and wants a token, which it prints the location of when it starts. The CLI, the folder and `--write` are fixed by whoever starts it. A client cannot change them. To reach it from another machine, use an SSH tunnel and set `SWRM_A2A_TOKEN` there.

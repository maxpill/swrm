<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Handoff

A handoff continues a conversation in another CLI, account or provider. The new agent gets the conversation as its own history, so it carries on instead of reviewing a pasted transcript.

In the browser or the reader, press `c` and pick a target. From the shell:

```sh
swrm handoff claude/<id> --to codex
swrm handoff codex/<id> --to claude@work --note "finish the tests first"
```

![Pressing c on a Claude conversation, choosing Codex and reading what it will get](assets/handoff.gif)

## What the target receives

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/handoff-dark.svg">
  <img alt="A Claude conversation continues in Codex with the same turns. Below, the three ways: fork, history, prompt." src="assets/handoff-light.svg">
</picture>

swrm picks the best way that works:

1. **Fork.** Same CLI and same account: the CLI forks the session itself.
2. **History.** Claude Code, Codex and OpenCode get a new session written in their own format. swrm reads it back and checks its shape before the launch. If the check fails, it removes the file and falls back to a prompt.
3. **Prompt.** Antigravity and Cursor get one message that holds the conversation.

`--mode native` turns the fallback into an error, and `--mode prompt` always sends a prompt.

## Long conversations

A handoff carries your first request and the newest turns, up to 60 kB. The full conversation is written to a markdown file that the new agent can read when it needs more.

`--summarize`, or `s` in the picker, asks the target to summarize the turns that did not fit. That uses the target's plan.

## Look before you launch

| Option          | Effect                                              |
| --------------- | --------------------------------------------------- |
| `--print`       | print what the target would get                     |
| `--dry-run`     | prepare the session, but do not launch it           |
| `--note TEXT`   | the first message for the new agent                 |
| `--full`        | carry every turn, without the size limit            |

Without a note, the new session opens and waits for you.

The original session does not change. The transcript files are private (mode 0600) and are removed after 30 days.

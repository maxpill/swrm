<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Loop: one prompt, all night

`swrm loop` gives the same prompt to one or more agents again and again, without asking you anything, until the time you set.

```sh
swrm loop "fix one lint warning, run the tests, commit" claude@work=2 codex --until 07:00
swrm loop - codex < night.md        # - reads the prompt from stdin
```

In the browser it is screen `5`. Press `n`, write the prompt, set how many agents each CLI and profile gets, and press `ctrl+s`.

![The loop screen: a running loop with three agents, what each one does now, and the answers of the last rounds](assets/loop.png)

A loop runs in the background. You can close swrm and the terminal, and the rounds go on. After a restart of the computer, `swrm loop resume <id>` picks it up again.

It works with Claude Code, Codex, Antigravity and OpenCode 2.

## Before you go to sleep

> **Every permission prompt is answered with yes.** The agents run without a sandbox and can do whatever you can do on this computer. Give them a folder with a git history, and a prompt that names what they must not touch.

- **The [guard](guard.md) still applies.** A `deny` rule blocks as always. Nobody is there to answer an `ask` rule: Claude Code is refused and carries on, and the other CLIs run the command. For the night, turn what matters into `deny`.
- **Codex needs its hook trusted.** Approve it once inside Codex with `/hooks`. swrm warns you before the start when it is not.
- **Start it in a project.** swrm warns you when the folder is your home or holds it, because the agents could change everything there.
- **Leave the lid open.** `keep awake` holds off sleep, and the screen may turn off, but a closed lid puts a Mac to sleep. Plug it in; swrm warns you when it runs on battery. This works on macOS only.

## Options

| Option               | Effect                                                                                      |
| -------------------- | ------------------------------------------------------------------------------------------- |
| `claude@work=3`      | three agents with this CLI and profile; without `=`, one                                    |
| `--until 07:00`      | start no new round after this time, or after a duration such as `8h`                        |
| `--rounds 10`        | how many rounds each agent does                                                             |
| `--round-limit 1h`   | end a round that hangs; one hour by default                                                 |
| `--here`             | all agents share this folder                                                                |
| `--worktrees`        | each agent gets a git worktree; the default from two agents in a repository                  |
| `--same-chat`        | one long conversation per agent; by default each round is a new one, so the context stays small |
| `--until-done`       | let an agent end its own rounds when nothing is left to do                                  |
| `--no-awake`         | let the Mac fall asleep                                                                     |

swrm adds a few lines after your prompt: which round and which agent this is, and that nobody can answer questions. Write the prompt so that one round is one finished piece of work, and have the agent leave notes in a file for the next round.

## When something goes wrong

- **The plan is used up.** An agent waits when its plan reaches 95%, and goes on after the reset. If the profile has a [failover](profiles.md), it moves there first, unless you named the profile. Antigravity and OpenCode do not report their limits, so there a failed round is tried again later.
- **A round fails.** The next one comes after a pause that grows from 5 seconds to 15 minutes. A round that ends within 30 seconds counts the same, so an agent with nothing to do does not burn your plan.
- **A round hangs.** It is ended after `--round-limit`, together with everything it started.

## In the morning

```sh
swrm loop list
swrm loop show <id>                 # rounds, time, cost, changes and the last answers
swrm loop stop <id>                 # now; --after-round lets the running rounds finish
swrm loop resume <id> --until 07:00
```

Agents with worktrees work on branches of their own. Look at them and take what you want as in a [race](race-and-blame.md), with the same id: `swrm race diff`, `pick` and `clean`. Every round is also a normal conversation in the session list.

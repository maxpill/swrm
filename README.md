<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
  <img alt="swrm: one terminal app for all your coding agents. Claude, Codex, OpenCode, Antigravity and Cursor come together in it." src="docs/assets/banner-light.svg">
</picture>

[![CI](https://github.com/maxpill/swrm/actions/workflows/ci.yml/badge.svg)](https://github.com/maxpill/swrm/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/maxpill/swrm)](https://github.com/maxpill/swrm/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

swrm sits around the command-line agents you already use: Claude Code, Codex, OpenCode, Antigravity and Cursor. It never replaces them and never talks to a model itself. It gives them one session browser, one shared config, and a way to hand work from one to another.

![The swrm session browser: sessions from four CLIs in one list, a whole conversation in the reader, then the cost of all of them](docs/assets/demo.gif)

## Install

macOS and Linux, on arm64 and amd64:

```sh
curl -fsSL https://raw.githubusercontent.com/maxpill/swrm/main/install.sh | sh
```

The script checks the download against the release's `SHA256SUMS` and puts one static binary in `~/.local/bin`. Or use a package manager:

```sh
brew install --cask maxpill/tap/swrm
uv tool install swrm-cli    # or: pipx install swrm-cli
```

On PyPI the name is `swrm-cli`; `swrm` there is another project. `uvx swrm-cli` runs it without installing anything.

To build it yourself you need Go 1.26:

```sh
git clone https://github.com/maxpill/swrm && cd swrm && go build ./cmd/swrm
```

## First steps

```sh
swrm            # the session browser; press ? for every key
swrm -          # resume the last session of this folder
swrm claude     # start a CLI, with your arguments passed through
```

These need no setup. To share config between your CLIs as well, run the guided setup:

```sh
swrm wizard     # finds your CLIs, offers a starter guard policy, then the first sync
```

swrm does not write to a CLI's config until you run a sync. `swrm sync --dry-run` shows every change first.

## See it in 34 seconds

Claude stops in the middle of a fix. One key hands the whole conversation to Codex, and one word finishes the job. GitHub starts it muted, so turn the sound on.

https://github.com/user-attachments/assets/b3b5a1c8-09a9-49f5-b725-805a8d696350

The bug, the handoff and the fix are real, with the waiting cut out. The 2 a.m. cut-off is staged, and the voice and music are AI-generated.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-it-works-dark.svg">
  <img alt="Claude, Codex, OpenCode and Antigravity feed one session list. All five CLIs share one config, synced both ways; Cursor shares only MCP servers." src="docs/assets/how-it-works-light.svg">
</picture>

- **Every session in one list.** Browse, read, search, resume, fork and trash conversations from all your CLIs. → [Sessions](docs/sessions.md)
- **Carry on in another CLI.** The new agent gets the conversation as its own history, not as a pasted wall of text. → [Handoff](docs/handoff.md)
- **Config you write once.** Skills, instructions, MCP servers, slash commands and subagents are synced both ways. → [Sync](docs/sync.md)
- **One guard for every agent.** Rules such as "never `rm -rf /`" and "ask before a force push" apply in each CLI. → [Guard](docs/guard.md)
- **Profiles.** Keep a work and a personal account, or run a CLI against another provider. → [Profiles](docs/profiles.md)
- **Agents working together.** Ask one agent from another, or give the same task to several and pick the best result. → [Ask](docs/ask.md), [Race and blame](docs/race-and-blame.md)
- **Work through the night.** Repeat one prompt in as many agents as you like, with every permission prompt answered, until the time you set. → [Loop](docs/loop.md)
- **Cost and search across all of them.** → [Search and stats](docs/search-and-stats.md)

<table>
  <tr>
    <td width="50%" valign="top">
      <b><a href="docs/handoff.md">Carry on in another CLI</a></b><br>
      Press <code>c</code>, pick where to go, and see what the next agent will get.
      <a href="docs/handoff.md"><img alt="Handing a Claude conversation to Codex, with a preview of what Codex receives" src="docs/assets/handoff.gif"></a>
    </td>
    <td width="50%" valign="top">
      <b><a href="docs/guard.md">Write a guard rule</a></b><br>
      Test it while you type, also against a command hidden behind <code>ssh</code>.
      <a href="docs/guard.md"><img alt="Writing a guard rule in a form that shows the verdict for a test command" src="docs/assets/guard.gif"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <b><a href="docs/race-and-blame.md">Race three agents</a></b><br>
      Run your tests on each result, take one, then ask who wrote a line.
      <a href="docs/race-and-blame.md"><img alt="Three agents work on one task; the table shows time, cost and test results, and one result is picked" src="docs/assets/race.gif"></a>
    </td>
    <td width="50%" valign="top">
      <b><a href="docs/search-and-stats.md">See where the money goes</a></b><br>
      Cost by CLI, day and model, read from the files on your machine.
      <a href="docs/search-and-stats.md"><img alt="The stats screen: cost for each CLI, a daily chart, models and plan limits" src="docs/assets/stats.png"></a>
    </td>
  </tr>
</table>

## What works in which CLI

|                                         | Claude Code | Codex | OpenCode       | Antigravity | Cursor         |
| --------------------------------------- | ----------- | ----- | -------------- | ----------- | -------------- |
| Launch, with a profile                  | ✓           | ✓     | ✓              | ✓           | key or env only |
| Browse, read, search, export, cost      | ✓           | ✓     | ✓              | ✓           | –              |
| Resume                                  | ✓           | ✓     | ✓              | ✓           | by id, or last |
| Fork at any turn                        | –           | ✓     | ✓              | –           | –              |
| Receive a handoff                       | as history  | as history | as history | as a prompt | as a prompt    |
| Live state: working, needs you, done    | ✓           | ✓     | –              | –           | –              |
| Answer `swrm ask`                       | ✓           | ✓     | –              | ✓           | –              |
| Run in a `swrm loop`                    | ✓           | ✓     | ✓              | ✓           | –              |
| Sync MCP servers                        | ✓           | ✓     | ✓              | ✓           | ✓              |
| Sync skills, instructions, commands, subagents, default model | ✓ | ✓ | ✓         | ✓           | –              |
| Guard                                   | hook        | hook  | permission map | hook        | –              |

A dash means the CLI offers no reliable way to do it. swrm then says so instead of guessing.

## Privacy

- Everything stays on your machine. swrm has no telemetry, no account and no server.
- It makes one automatic network request: a public table of model prices, at most once a day. `SWRM_OFFLINE=1` turns that off.
- Your conversations are read from the files the CLIs already keep. swrm's own caches live in `~/.config/swrm`.
- The shared config holds the _names_ of environment variables, never the keys themselves. Antigravity and Cursor need the value in their own config file, which is then private to you.

[SECURITY.md](SECURITY.md) lists what swrm reads and writes, and how to report a vulnerability.

## Documentation

| For users                                    |                                                       |
| -------------------------------------------- | ----------------------------------------------------- |
| [Sessions](docs/sessions.md)                 | the browser, the reader, live sessions, forks, trash  |
| [Handoff](docs/handoff.md)                   | continuing a session in another CLI                   |
| [Profiles](docs/profiles.md)                 | accounts, providers, folder bindings                  |
| [Sync](docs/sync.md)                         | the shared store and how changes travel               |
| [Guard](docs/guard.md)                       | command rules and their limits                        |
| [Ask](docs/ask.md)                           | one agent asking another; A2A                         |
| [Race and blame](docs/race-and-blame.md)     | one task for several agents; who wrote a line         |
| [Loop](docs/loop.md)                         | one prompt in several agents, all night               |
| [Search and stats](docs/search-and-stats.md) | the query syntax, cost and budgets                    |
| [Configuration](docs/configuration.md)       | files, environment variables, moving to a new machine |

`swrm help` lists every command, and `swrm <command> --help` explains one.

To work on swrm itself, start with [CONTRIBUTING.md](CONTRIBUTING.md) and [docs/internals](docs/internals/architecture.md).

## Status

swrm is young and used daily by its author, mostly on macOS. Linux is supported and tested in CI. Tab opening and notifications work on macOS only. Windows is not supported. The CLIs it wraps change often, so please [report](https://github.com/maxpill/swrm/issues) anything that breaks after an update.

swrm is an independent project. It is not affiliated with Anthropic, OpenAI, Google, Anysphere or the OpenCode project.

## License

Made by [Max Pilzys](https://github.com/maxpill). [MIT](LICENSE). The syntax highlighting definitions in `internal/chromalexers` come from [Chroma](https://github.com/alecthomas/chroma) and keep their own [license](internal/chromalexers/COPYING).

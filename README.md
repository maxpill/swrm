# swrm

**One terminal app for all your coding agents.**

[![CI](https://github.com/maxpill/swrm/actions/workflows/ci.yml/badge.svg)](https://github.com/maxpill/swrm/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/maxpill/swrm)](https://github.com/maxpill/swrm/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

swrm sits around the command-line agents you already use: Claude Code, Codex, OpenCode, Antigravity and Cursor. It never replaces them and never talks to a model itself. It gives them one session browser, one shared config, and a way to hand work from one to another.

![The swrm session browser: a list of sessions from several CLIs beside a conversation](docs/demo.gif)

- **Every session in one list.** Browse, read, search, resume, fork and trash conversations from all your CLIs. → [Sessions](docs/sessions.md)
- **Carry on in another CLI.** The new agent gets the conversation as its own history, not as a pasted wall of text. → [Handoff](docs/handoff.md)
- **Config you write once.** Skills, instructions, MCP servers, slash commands and subagents are synced both ways. → [Sync](docs/sync.md)
- **One guard for every agent.** Rules such as "never `rm -rf /`" and "ask before a force push" apply in each CLI. → [Guard](docs/guard.md)
- **Profiles.** Keep a work and a personal account, or run a CLI against another provider. → [Profiles](docs/profiles.md)
- **Agents working together.** Ask one agent from another, or give the same task to several and pick the best result. → [Ask](docs/ask.md), [Race and blame](docs/race-and-blame.md)
- **Cost and search across all of them.** → [Search and stats](docs/search-and-stats.md)

## Install

macOS and Linux, on arm64 and amd64:

```sh
curl -fsSL https://raw.githubusercontent.com/maxpill/swrm/main/install.sh | sh
```

The script checks the download against the release's `SHA256SUMS` and puts one static binary in `~/.local/bin`. To build it yourself you need Go 1.26:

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
| [Search and stats](docs/search-and-stats.md) | the query syntax, cost and budgets                    |
| [Configuration](docs/configuration.md)       | files, environment variables, moving to a new machine |

`swrm help` lists every command, and `swrm <command> --help` explains one.

To work on swrm itself, start with [CONTRIBUTING.md](CONTRIBUTING.md) and [docs/internals](docs/internals/architecture.md).

## Status

swrm is young and used daily by its author, mostly on macOS. Linux is supported and tested in CI. Tab opening and notifications work on macOS only. Windows is not supported. The CLIs it wraps change often, so please [report](https://github.com/maxpill/swrm/issues) anything that breaks after an update.

swrm is an independent project. It is not affiliated with Anthropic, OpenAI, Google, Anysphere or the OpenCode project.

## License

[MIT](LICENSE). The syntax highlighting definitions in `internal/chromalexers` come from [Chroma](https://github.com/alecthomas/chroma) and keep their own [license](internal/chromalexers/COPYING).

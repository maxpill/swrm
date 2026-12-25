<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Changelog

This file follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org). Until 1.0, a minor version can change commands and file formats.

## [Unreleased]

### Added

- `swrm loop` and the loop screen (`5`): one prompt repeated in any number of agents of Claude Code, Codex, Antigravity and OpenCode 2, unattended. It answers every permission prompt with yes, keeps the guard on, waits for the plan to reset, keeps the Mac awake and goes on after the terminal closes.
- The loop screen shows every agent live, in a pane of its own. While a loop runs you can change its prompt and its end, add agents, and stop or start each one (`swrm loop change`, `stop`, `resume`). `swrm loop rm` deletes a loop with its worktrees.

### Fixed

- A word such as "down" typed fast into a form was taken for the arrow key.
- A handoff to Codex 0.178 or newer ended with an error, because Codex refuses `--add-dir` when it resumes.
- `swrm sync --dry-run` could show a token from the arguments of an MCP server in Codex's `config.toml`, when the file began with a byte order mark.

## [0.3.0] - 2026-12-25

The first public release.

- One browser for the sessions of Claude Code, Codex, OpenCode and Antigravity: read, search, resume, fork, export and trash.
- Handoff of a conversation to another CLI, account or provider, as native history where the target allows it.
- Two-way sync of skills, instructions, MCP servers, slash commands, subagents, guard rules and default models, with Cursor for MCP servers.
- A command guard with one policy for every CLI.
- Profiles for accounts and providers, with folder bindings, login state and plan usage.
- Installs from Homebrew, PyPI (as `swrm-cli`) or with a script, for macOS and Linux on arm64 and amd64.
- `swrm ask` and an A2A server, `swrm race`, `swrm blame`, live sessions with macOS notifications, and usage statistics with a monthly budget.

<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Security

## Reporting a vulnerability

Please use GitHub's private form: **Security → Report a vulnerability** on the [repository page](https://github.com/maxpill/swrm/security/advisories/new). Do not open a public issue. You should get an answer within a week.

Only the latest release gets fixes.

## What swrm can reach

swrm runs as you, without extra privileges. It has no telemetry, no account and no server of its own.

**It reads** the session files, databases and config of the CLIs you have installed, and the output of their own commands for version, login state and plan usage.

**It writes** to:

- `~/.config/swrm`, its own folder. Files that hold conversation text, logins or copies of your config are private to you (mode 0600).
- the CLIs' config files, only after your first sync, and only inside its own marked entries. It makes a backup first.
- new session files for a handoff or a fork, in the target CLI's own folder.
- git worktrees and branches named `race/…`, when you start a race.

**It connects** to:

| Host                          | When                                                                         |
| ----------------------------- | ---------------------------------------------------------------------------- |
| `raw.githubusercontent.com`   | the public model price table, at most once a day; `SWRM_OFFLINE=1` stops it  |
| `api.github.com`              | only for `swrm self-update`                                                  |
| an A2A agent                  | only the address you give to `swrm ask`                                      |

The vendor CLIs make their own connections. swrm starts them for you, also in the background: for example `claude -p /usage`, to show how much of a plan is left. `swrm config export --gist` and `--repo` upload through the GitHub CLI when you ask for it.

## Secrets

- The shared store holds names of environment variables, not values.
- Antigravity and Cursor cannot read a variable by name in their MCP config. For them swrm writes the value into their own file, with mode 0600.
- Profile tokens are in the macOS keychain. On Linux they are in a file with mode 0600.
- `swrm config export` replaces values that look like secrets. That is a help, not a guarantee.

## What the guard is, and is not

The [guard](docs/guard.md) stops accidental commands. It is not a sandbox and not a security boundary against an agent that tries to get around it. A way to slip past a rule on purpose is a known limit. A plain command that a rule should catch and does not is a bug, and a report is welcome.

`swrm ask` without `--write` keeps an agent from changing files. It does not keep it from reading them.

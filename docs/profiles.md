<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Profiles

A profile is a second way to start a CLI. It is one of two things:

- **an account**, with a config folder of its own, so two logins stay apart, or
- **a provider**, which is a set of environment variables that points the CLI at another API.

Every CLI also has a `standard` profile: its own default login, which swrm never changes.

```sh
swrm profile                              # every CLI and profile: who is signed in, plan and limits
swrm profile add claude@work              # an account with its own home
swrm profile login claude@work
swrm claude@work                          # start it
```

A provider profile names its key instead of holding it. The value is read from your shell at launch:

```sh
swrm profile add claude@glm --env 'ANTHROPIC_BASE_URL=https://api.example.com/anthropic,ANTHROPIC_AUTH_TOKEN=$EXAMPLE_API_KEY'
```

For a single run, `swrm claude --env NAME=VALUE` does the same without a profile.

The `clis` tab of the manage screen (`3`) does all of this with a form.

![The clis tab: every CLI with its profiles, and the account, plan limits, home and folders of the selected one](assets/profiles.png)

## How each CLI is kept apart

| CLI         | What an account profile sets                             |
| ----------- | -------------------------------------------------------- |
| Claude Code | `CLAUDE_CONFIG_DIR`                                      |
| Codex       | `CODEX_HOME`                                             |
| OpenCode    | `XDG_DATA_HOME` and `XDG_STATE_HOME`                     |
| Antigravity | `HOME`, with your shared dotfiles linked in              |
| Cursor      | no home of its own; use a token or environment variables |

Homes are under `~/.config/swrm/accounts/<cli>/<name>`. Claude Code and Codex homes get your shared config through [sync](sync.md), so the guard and your skills work there too.

`swrm profile token claude@work` stores a token. On macOS it goes to the keychain. On Linux it goes to a file with mode 0600 in the profile's home.

## Defaults and folders

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/profiles-dark.svg">
  <img alt="The folder decides what swrm claude starts: your own login, a second account, or another provider." src="assets/profiles-light.svg">
</picture>

```sh
swrm profile default claude@work              # what plain `swrm claude` starts
swrm profile bind claude@work ~/work          # use it in this folder and below
swrm profile unbind claude@work ~/work
```

A binding wins over the default, and the deepest folder wins over its parents.

## Plan limits

`swrm profile usage` shows how much of each plan is used. Claude Code answers through its own `/usage`, and Codex records the numbers in its session files.

`swrm profile failover` sets the profiles to use once a plan's limit is reached, and `swrm profile rotate` makes the next account the default.

> **Check your vendor's terms first.** Moving between your own work and personal accounts is ordinary use. Using several accounts to get around a usage limit may not be: OpenAI's terms forbid circumventing rate limits or restrictions, and Anthropic's usage policy forbids intentionally bypassing its restrictions. swrm does neither unless you set it up, and the responsibility is yours.

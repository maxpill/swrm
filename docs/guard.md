<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Guard

The guard checks each shell command an agent wants to run against rules you write once. It can deny the command, ask you first, or allow it.

**It is a seat belt, not a sandbox.** It stops accidents. An agent that tries to get around it can. See [what it does not catch](#what-it-does-not-catch).

## Rules

`swrm wizard` offers a starter policy: no recursive delete of `/` or your home, no disk formatting, no shutdown, and a question before a force push. Your own rules go next to them:

```sh
swrm policy add --id no-prod --ask --match 'kubectl * --context prod*' --message 'this is production'
swrm policy test 'kubectl get pods --context prod-eu'
swrm policy list
swrm policy remove no-prod
```

`policy test` exits with 0 for allow, 1 for ask and 2 for deny, so it also works in scripts. The form in the manage screen (`3`) tests a rule while you type it.

The rules are in `~/.config/swrm/store/hooks/policy.toml`:

```toml
[[rule]]
id = "no-prod"
match = ["kubectl * --context prod*"]
decision = "ask"            # deny, ask or allow
message = "this is production"
# match_type = "regex"      # default: glob
# targets = ["claude"]      # default: every CLI
```

Deny beats ask, and ask beats allow. A glob covers the whole command, and a trailing ` *` also matches the command without arguments.

![Writing a rule in the manage screen, with the verdict for a test command changing as you type](assets/guard.gif)

## How a command is read

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/guard-dark.svg">
  <img alt="A command is split at the double ampersand, then ssh and sudo are peeled away. The kubectl command inside matches an ask rule." src="assets/guard-light.svg">
</picture>

The guard does not only compare text. It splits `a && b | c`, looks inside `bash -c '…'`, `ssh host '…'`, `sudo`, `env`, `xargs`, `find -exec`, `uv run`, `npx` and similar wrappers, and ignores text that is only data, such as a commit message or a heredoc for `cat`.

Allow rules are stricter. They match only the command as written, so `git status*` does not allow `sudo git status`.

## What each CLI does with it

| CLI         | How the rules arrive                                                             |
| ----------- | -------------------------------------------------------------------------------- |
| Claude Code | a hook before each command, plus native `permissions` rules                      |
| Codex       | a hook, plus `rules/swrm.rules`. You must trust the hook once inside Codex       |
| Antigravity | a hook, plus native `command(…)` rules                                           |
| OpenCode    | its own `permission.bash` map. It has no hook, so regex rules do not apply there |
| Cursor      | none                                                                             |

Codex has no way for a hook to ask. An `ask` rule is a warning there, or a deny with `SWRM_HOOK_STRICT=1`.

If the hook itself fails, for example because of a broken policy file, the command is denied. `swrm doctor` warns when a hook is missing, untrusted or switched off.

## What it does not catch

- `eval "$(…)"`, process substitution, and variables or aliases that hide a command
- code run by an interpreter (`python -c`) or a task runner (`make`, `npm run`)
- tools other than the shell, such as an MCP server that deletes files
- anything in Cursor

Use a container or a separate user account when you need real isolation.
